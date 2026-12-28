package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/device"
	"clara/internal/logging"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

type job struct {
	turn, conversation, account, title, kind, cwd string
	modelAlias, effort, runtimeMode               string
	planID                                        string
	plan, temporary                               bool
	temporaryPersonalization                      *bool
	project                                       *projectWorkspace
	researchCleanup                               *researchTaskCleanup
	tick                                          *tickResidentResult
	web                                           []tool.Tool
	mcp                                           *mcpRun
	documents                                     *documentSession
	asr                                           *asrSession
}

func (j job) privateFilesUsed(images *imageViewSession) bool {
	return images.privateUsed.Load() ||
		j.documents != nil && j.documents.privateUsed.Load() ||
		j.asr != nil && j.asr.privateUsed.Load()
}

func (j job) inPlanMode() bool { return j.kind == "ordinary" && j.plan }

type checkpoint struct {
	MCPBindings              map[string]string       `json:",omitempty"`
	Script                   json.RawMessage         `json:",omitempty"`
	DevicePin                *device.DesktopIdentity `json:",omitempty"`
	DeviceUnknown            bool                    `json:",omitempty"`
	Questions                *tool.QuestionBatch     `json:",omitempty"`
	StagedQuestionUsage      *model.Usage            `json:",omitempty"`
	Runtime                  *tool.RuntimeState      `json:",omitempty"`
	PromptWindow             json.RawMessage         `json:"-"`
	Temporary                bool                    `json:",omitempty"`
	TemporaryPersonalization *bool                   `json:",omitempty"`
	PrivateImage             bool                    `json:"Knowledge,omitempty"` // Keep the stored flag for private images on resume.
	PendingMemory            []memoryChange          `json:",omitempty"`
	PendingContext           []prompt.InputSnapshot  `json:",omitempty"`
	PendingInputs            int                     `json:",omitempty"` // Unsent messages at the end of History.
	Rewrite                  *contextRewrite         `json:",omitempty"`
	ContextVersion           int64
	StagedFinal              bool
	History                  []model.Message
	Staged                   []model.Message
	Results                  map[string]model.Message
	Effects                  map[string]bool
	ReadCalls                map[string]bool
	Final                    string
	Complete                 bool
	PlanOutcome              string `json:",omitempty"`
	PlanSummary              string `json:",omitempty"`
	ReviewReminder           string `json:",omitempty"`
	ReplyReminderFor         int64  `json:",omitempty"`
	ReplyAcceptedFor         *int64 `json:",omitempty"`
	StagedReplyInputID       int64  `json:",omitempty"`
	ModelReplayable          *bool  `json:",omitempty"`
	ToolBoundary             *bool  `json:",omitempty"` // Nil in checkpoints written before tool boundaries were tracked.
	RecoveryBlocked          bool   `json:",omitempty"`
	ContinuationSequence     int64  `json:",omitempty"`
}

func (state *checkpoint) appendPendingInputs(messages ...model.Message) {
	state.History = append(state.History, messages...)
	state.PendingInputs += len(messages)
}

func (s *Service) run(ctx context.Context, j job) error {
	conversation, err := s.Get(ctx, j.account, j.conversation)
	if err != nil {
		return err
	}
	j.project, err = readProject(ctx, s.DB.Client, j.account, conversation.GroupID)
	if errors.Is(err, blob.ErrProjectFolderRequired) {
		state, beginErr := s.begin(ctx, j)
		if beginErr != nil || state == nil {
			return beginErr
		}
		return s.finish(ctx, j, state, "stopped", storedStatus("project_folder_required", blob.ErrProjectFolderRequired.Error()))
	}
	if err != nil {
		return err
	}
	return s.execute(ctx, j, s.stream, nil)
}

func (s *Service) execute(ctx context.Context, j job, stream func(context.Context, job, *checkpoint, model.LanguageModel) error, checkCompletion func(context.Context, job, *checkpoint) error) (runErr error) {
	ctx = logging.WithRunID(ctx, j.turn)
	state, err := s.begin(ctx, j)
	if err != nil {
		return err
	}
	if state == nil {
		return nil
	}
	j.researchCleanup = newResearchTaskCleanup(ctx)
	defer func() { j.researchCleanup.finish(ctx, runErr) }()
	j.temporary, j.temporaryPersonalization = state.Temporary, state.TemporaryPersonalization
	state.ModelReplayable = new(false)
	if j.kind == "ordinary" && state.ToolBoundary == nil {
		state.ToolBoundary = new(false)
	}
	if j.temporary {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	state.discardLegacyPrompt()
	if err := s.recoverQuestions(ctx, j, state); err != nil {
		if errors.Is(err, errQuestionPending) {
			s.Log.DebugContext(ctx, "agent run waiting for user input")
			return nil
		}
		return err
	}
	if err := recoverDeliveries(ctx, s.DB.Client, j.turn, state); err != nil {
		return err
	}
	if err := s.recoverToolEffects(ctx, s.DB.Client, j, state); err != nil {
		return err
	}
	start, usage := len(state.History), state.StagedQuestionUsage
	unknown := state.recoverPending()
	if state.DeviceUnknown {
		return s.finish(ctx, j, state, "interrupted", desktopUnknownStatus())
	}
	if unknown {
		return s.finish(ctx, j, state, "interrupted", storedStatus("execution_interrupted", "An operation started but its outcome is unknown. Check the device or channel before sending a new message."))
	}
	if batch := tool.CollectQuestions(state.History[start:]); batch != nil {
		if batch.Sync {
			state.pauseForQuestions(batch)
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
				return err
			}
			if err := writeCheckpoint(ctx, s.DB, tx, j, state); err != nil {
				return err
			}
			if usage != nil {
				if err := recordUsage(ctx, tx, j.account, *usage); err != nil {
					return err
				}
			}
			if !batch.Sync {
				return postQuestions(ctx, s.DB, tx, j, batch)
			}
			return nil
		}); err != nil {
			return err
		}
	} else if err := s.save(ctx, j, state); err != nil {
		return err
	}
	trackTyping := s.ChannelTyping
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.Complete {
			if checkCompletion != nil {
				if err := checkCompletion(ctx, j, state); err != nil {
					if errors.Is(err, errMessageNotSent) {
						return s.finish(ctx, j, state, "failed", storedStatus("resident_reply_not_sent", errMessageNotSent.Error()))
					}
					return err
				}
				if !state.Complete {
					if err := s.save(ctx, j, state); err != nil {
						return err
					}
					continue
				}
			}
			if j.planID != "" && state.PlanOutcome == "" && state.Questions == nil {
				if err := s.continueTrackedPlan(ctx, j, state); err != nil {
					return err
				}
				continue
			}
			finished, err := s.complete(ctx, j, state)
			if err != nil || finished {
				return err
			}
			continue
		}
		if _, err := s.receive(ctx, j, state); err != nil {
			return err
		}
		language, modelErr := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
		if language == nil || modelErr != nil {
			state.ModelReplayable = new(true)
			s.Log.WarnContext(ctx, "agent model unavailable", "error_type", fmt.Sprintf("%T", modelErr))
			failure := relay.Failure{Code: "model_not_configured", Message: "No model is configured."}
			switch {
			case errors.Is(modelErr, relay.ErrModel):
				failure = relay.Failure{Code: "model_unavailable", Message: relay.ErrModel.Error()}
			case modelErr != nil:
				failure = relay.DiagnoseFailure(modelErr)
				if failure.Code == "" {
					failure = relay.Failure{Code: "model_setup_failed", Message: "The service could not initialize the selected model."}
				}
			}
			return s.finish(ctx, j, state, "failed", formatRunFailure(j.turn, failure))
		}
		if trackTyping != nil && j.kind == "clara" {
			typingCtx, cancelTyping := context.WithCancel(ctx)
			done := make(chan struct{})
			go func(track func(context.Context, string, string)) {
				defer close(done)
				track(typingCtx, j.account, j.turn)
			}(trackTyping)
			defer func() {
				cancelTyping()
				<-done
			}()
			trackTyping = nil
		}
		if err := stream(ctx, j, state, language); err != nil {
			if errors.Is(err, errSleeping) {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.recoverToolEffects(ctx, s.DB.Client, j, state); err != nil {
				return err
			}
			unknown := state.recoverPending()
			if state.DeviceUnknown {
				return s.finish(ctx, j, state, "interrupted", desktopUnknownStatus())
			}
			if unknown || errors.Is(err, core.ErrScriptInterrupted) {
				return s.finish(ctx, j, state, "interrupted", storedStatus("execution_interrupted", "The outcome of an operation is unknown. Verify it before sending a new message."))
			}
			if errors.Is(err, ErrPersonalAgent) {
				return s.finish(ctx, j, state, "stopped", storedStatus("personal_agent_unavailable", err.Error()))
			}
			s.Log.WarnContext(ctx, "agent model or checkpoint failed", "error_type", fmt.Sprintf("%T", err))
			return s.finish(ctx, j, state, "failed", runFailureDetail(j.turn, err))
		}
		state.Complete = true
		if err := s.save(ctx, j, state); err != nil {
			return err
		}
	}
}

func (s *Service) begin(ctx context.Context, j job) (*checkpoint, error) {
	var state *checkpoint
	var resumed bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		chat, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), dispatchableRunState()).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		blocked, err := hasUnconfirmedRun(ctx, tx.Client(), j.conversation)
		if err != nil || blocked {
			return err
		}
		if current.WakeAt > now() || chat.Paused {
			return nil
		}
		waiting, err := tx.QuestionWait.Query().Where(questionwait.TurnIDEQ(j.turn),
			questionwait.ResolvedAtEQ(0), questionwait.Asynchronous(false), questionwait.DeadlineMsEQ(0)).Exist(ctx)
		if err != nil || waiting {
			return err
		}
		state, err = readRunCheckpoint(ctx, tx.Client(), j.conversation, current.Checkpoint)
		if err != nil {
			return err
		}

		if current.WaitingDeviceID != "" {
			ok, err := s.resumeDesktop(ctx, tx, j, current, state)
			if !ok || err != nil {
				state = nil
				return err
			}
		}
		if chat.Temporary && !state.Temporary {
			state.Temporary, state.TemporaryPersonalization = true, chat.TemporaryPersonalization
		}
		if current.State == run.StateRunning {
			if err := s.settleOpenActivities(ctx, tx, j, state); err != nil {
				return err
			}
			if j.kind == "ordinary" && current.WakeAt == 0 {
				if err := s.recoverTeam(ctx, tx, j, state); err != nil {
					return err
				}
			}
			if state.Runtime != nil && state.Runtime.WakeAt != 0 {
				if err := s.wakeRuntime(ctx, tx, j, state.Runtime); err != nil {
					return err
				}
			}
			resumed = true
			var pendingOperation string
			if state.Rewrite != nil {
				pendingOperation = state.Rewrite.Operation
			}
			if err := finishRunContextOperations(ctx, s.DB, tx, j.conversation, j.turn, pendingOperation, "interrupted"); err != nil {
				return err
			}
			if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.turn),
				event.KindIn("text.delta", "reasoning.preview", ModelRetryEvent, ModelRetryEndEvent, ModelPartialEvent)).Exec(ctx); err != nil {
				return err
			}
			return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "resume", "Resumed from a checkpoint")
		}
		resumePlan := false
		if current.PlanID != "" {
			key := approvalMessageKey(current.ConversationID, current.PlanID)
			hasApproval, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(current.ID),
				turninput.HasMessageWith(message.KeyEQ(key))).Exist(ctx)
			if err != nil {
				return err
			}
			if !hasApproval {
				state.appendPlanContinuation(current.ID)
				resumePlan = true
			}
		}
		if err := tx.Run.UpdateOneID(j.turn).SetState(run.StateRunning).Exec(ctx); err != nil {
			return err
		}
		if !chat.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
		}
		if state.Temporary || resumePlan {
			if err := writeCheckpoint(ctx, s.DB, tx, j, state); err != nil {
				return err
			}
		}
		return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "state", "running")
	})
	if err == nil && state != nil {
		s.Log.DebugContext(ctx, "agent run started", "conversation_id", j.conversation, "kind", j.kind, "resumed", resumed)
	}
	return state, err
}

func readRunCheckpoint(ctx context.Context, client *ent.Client, owner string, raw []byte) (*checkpoint, error) {
	working, err := workingContext(ctx, client, owner)
	if err != nil {
		return nil, err
	}
	state := &checkpoint{}
	if len(raw) > 0 {
		err = json.Unmarshal(raw, state)
	} else {
		err = json.Unmarshal(working.History, &state.History)
	}
	if err != nil {
		return nil, err
	}
	state.History = pairedProviderTools(state.History)
	state.ContextVersion, state.PromptWindow = working.Version, working.PromptWindow
	return state, nil
}

func marshalCheckpoint(state *checkpoint) (checkpoint, []byte, error) {
	persisted := *state
	persisted.ContextVersion++
	persisted.History = redactImageCalls(state.History)
	persisted.Staged = redactImageCalls(state.Staged)
	if state.Rewrite != nil {
		rewrite := *state.Rewrite
		rewrite.History = redactImageCalls(rewrite.History)
		persisted.Rewrite = &rewrite
	}
	raw, err := json.Marshal(&persisted)
	if err != nil {
		return persisted, nil, err
	}
	if len(raw) > core.MaxStateBytes || len(state.PromptWindow) > core.MaxContextStateBytes {
		return persisted, nil, errAgentContextLimit
	}
	return persisted, raw, nil
}

func writeCheckpoint(ctx context.Context, db *store.Store, tx *ent.Tx, j job, state *checkpoint) error {
	return writeCheckpointForState(ctx, db, tx, j, state, run.StateRunning)
}

func writeCheckpointForState(ctx context.Context, db *store.Store, tx *ent.Tx, j job, state *checkpoint, expected run.State) (err error) {
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			err = &checkpointError{cause: err}
		}
	}()
	if j.tick != nil {
		running, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation),
			run.BackgroundTickEQ(true), run.StateEQ(expected)).Exist(ctx)
		if err != nil {
			return err
		}
		if !running {
			return context.Canceled
		}
		return nil
	}
	persisted, raw, err := marshalCheckpoint(state)
	if err != nil {
		return err
	}
	if _, err := db.LockConversation(ctx, tx, j.conversation); err != nil {
		return err
	}
	count, err := tx.Run.Update().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(expected)).
		SetCheckpoint(raw).Save(ctx)
	if err != nil {
		return err
	}
	if count == 0 {
		return context.Canceled
	}
	history, err := json.Marshal(persisted.History)
	if err != nil {
		return err
	}
	update := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(j.conversation), agentcontext.VersionEQ(state.ContextVersion)).
		SetHistory(history).AddVersion(1)
	if state.PromptWindow == nil {
		update.ClearPromptWindow()
	} else {
		update.SetPromptWindow(state.PromptWindow)
	}
	n, err := update.Save(ctx)
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrBusy
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, committing *ent.Tx) error {
			if err := next.Commit(ctx, committing); err != nil {
				return err
			}
			state.ContextVersion = persisted.ContextVersion
			return nil
		})
	})
	return nil
}

func (s *Service) save(ctx context.Context, j job, state *checkpoint) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error { return writeCheckpoint(ctx, s.DB, tx, j, state) })
}

func withAttachments(body string, files []MessageAttachment, root string) string {
	var direct, quoted strings.Builder
	direct.WriteString(body)
	for _, file := range files {
		label := "Attachment: "
		if file.Directory {
			label = "Folder attachment: "
		}
		line := "\n" + label + inputAttachmentURI(file)
		if file.Quoted {
			quoted.WriteString(line)
		} else {
			direct.WriteString(line)
		}
	}
	if quoted.Len() > 0 {
		direct.WriteString("\nAttachments from the quoted message:")
		direct.WriteString(quoted.String())
	}
	return direct.String()
}

func inputAttachmentURI(file MessageAttachment) string {
	name := file.Path
	if !blob.IsConversationFilePath(name) {
		name = agentfs.MountRoot + name
	}
	return (agentfs.Target{Scheme: "local", Path: name}).String()
}

type messageHeader struct {
	id, inboxMessageID           string
	event, channel, channelLabel string
	createdAt                    int64
	source                       *wire.InboundSource
	zone                         *time.Location
}

func (header messageHeader) forConversation() messageHeader {
	switch header.event {
	case "user":
		header.channel = "web"
	case "clara":
		header.channel = "internal"
	case "channel":
	default:
		header.channel = ""
	}
	return header
}

func (s *Service) receive(ctx context.Context, j job, state *checkpoint) ([]model.Message, error) {
	root := workspaceRoot(j.project)
	var rows []pendingRunInput
	var staged []string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		rows, err = pendingRunInputs(ctx, tx.Client(), j, root)
		if err != nil {
			return err
		}
		staged, err = tx.Submission.Query().Where(queuedSubmissions(j.conversation)...).Where(submission.TurnIDEQ(j.turn)).
			Order(ent.Asc(submission.FieldID)).Select(submission.FieldKey).Strings(ctx)
		return err
	})
	if err != nil || len(rows)+len(staged) == 0 {
		return nil, err
	}
	memory, err := s.readMemoryChange(ctx, j, state)
	if err != nil {
		return nil, err
	}
	snapshot, zone, err := s.captureInputContext(ctx, j, j.cwd, len(state.History), true)
	if err != nil {
		return nil, err
	}
	var input []model.Message
	var next checkpoint
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		chat, err := s.DB.LockConversation(ctx, tx, j.conversation)
		if err != nil {
			return err
		}
		delivered, err := hasDeliveredInput(ctx, tx, j)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(rows)+len(staged))
		for _, row := range rows {
			seen[row.ID] = true
		}
		if len(staged) > 0 {
			items, err := tx.Submission.Query().Where(queuedSubmissions(j.conversation)...).Where(submission.TurnIDEQ(j.turn), submission.KeyIn(staged...)).
				Order(ent.Asc(submission.FieldID)).All(ctx)
			if err != nil {
				return err
			}
			for _, item := range items {
				key := ""
				if delivered {
					key = steeringMessageKey(chat, j.turn, item.Key)
				}
				if err := s.commitSubmission(ctx, tx, chat, item, j.turn, key); err != nil {
					return err
				}
				seen[item.Key] = true
			}
			if len(items) > 0 {
				if err := queueChanged(ctx, s.DB, tx, j.conversation); err != nil {
					return err
				}
			}
		}
		pending, err := pendingRunInputs(ctx, tx.Client(), j, root)
		if err != nil {
			return err
		}
		// Only deliver inputs already present when the memory was read. A later
		// receive will snapshot memory before delivering any newer input.
		var consumed []pendingRunInput
		quoteChars := s.Blobs.Limits().QuoteChars
		for _, row := range pending {
			if !seen[row.ID] {
				continue
			}
			body := row.Body
			if row.Role == "delegation" && j.kind == "clara" {
				body, err = s.delegationInput(ctx, tx, row)
				if err != nil {
					return err
				}
			}
			if row.Role == "clara" && j.kind == "ordinary" {
				body, err = s.assignmentInput(ctx, tx, j, row)
				if err != nil {
					return err
				}
			}
			quote := limitedReplyQuote(row.QuotedBody, row.QuoteRef, row.ChannelQuote, quoteChars)
			if len(row.QuestionReplies) > 0 {
				body = row.QuestionReplies.ModelText()
			} else if row.RevisedRequest {
				body = withRevisedRequest(withQuestionQuote(body, row.QuestionQuote), quote)
			} else if row.QuestionQuote != "" {
				body = withQuestionQuote(body, row.QuestionQuote)
			} else if row.QuotedBody != "" {
				body = withReplyQuote(body, quote)
			}
			manifest, err := s.attachmentDetails(ctx, tx, j.conversation, "Attachment paths", withAttachments("", row.Attachments, root))
			if err != nil {
				return err
			}
			body += manifest
			header := messageHeader{id: row.ID, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
			if j.kind == "ordinary" {
				header = header.forConversation()
			} else if row.Role == AutomationInbox {
				// Previously queued notices stored the ID after the notification text.
				header.id = ""
				header.inboxMessageID = strings.TrimPrefix(row.Body, "New inbox message: ")
				body = inboxNotice
			}
			message := model.NewUserMessage(header.prependAt(body, zone))
			message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.turn}
			if len(row.QuestionReplies) > 0 {
				message.Metadata.QuestionID = row.QuestionReplies[0].QuestionItemID
			}
			if row.Role == "clara" && j.kind == "ordinary" {
				message.Metadata.DispatchMessageID = row.MessageKey
			}
			if delivered {
				message.Metadata.Kind = "steering"
			}
			input = append(input, message)
			consumed = append(consumed, row)
		}
		if len(consumed) == 0 {
			return nil
		}
		next = *state
		next.Complete = false
		if memory != nil {
			next.PendingMemory = append(slices.Clone(next.PendingMemory), *memory)
		}
		next.PendingContext = append(slices.Clone(next.PendingContext), snapshot)
		next.appendPendingInputs(input...)
		for _, row := range consumed {
			if err := s.deliverRunInput(ctx, tx, j, row); err != nil {
				return err
			}
		}
		return writeCheckpoint(ctx, s.DB, tx, j, &next)
	})
	if err != nil {
		return nil, err
	}
	if len(input) > 0 {
		*state = next
	}
	return input, nil
}

type pendingRunInput struct {
	QuestionReplies                                               tool.QuestionReplies
	ID, Role, Body, ReplyTo, QuotedBody, ChannelID, QuestionQuote string
	MessageKey, ChannelLabel, QuoteRef                            string
	ChannelSource                                                 *wire.InboundSource
	Attachments                                                   []MessageAttachment
	CreatedAt, MessageID, ResidentEventID                         int64
	RevisedRequest, ChannelQuote                                  bool
}

func withRevisedRequest(body, original string) string {
	prompt := "The user revised the earlier request. Follow the revised request where the two differ. Keep earlier work that still applies. Do not repeat completed operations or operations with unknown outcomes just because of this revision."
	if original != "" {
		prompt += "\n\nEarlier request for reference:\n" + original
	}
	return prompt + "\n\nRevised request:\n" + body
}

func pendingRunInputs(ctx context.Context, client *ent.Client, j job, root string) ([]pendingRunInput, error) {
	var inputs []pendingRunInput
	if j.kind == "clara" {
		events, err := client.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(false)).Order(ent.Asc(residentevent.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		var sources []*ent.Message
		for _, event := range events {
			row := pendingRunInput{ID: event.Key, Role: event.Kind, Body: event.Body,
				ChannelID: "internal", CreatedAt: event.CreatedAt, ResidentEventID: event.ID}
			if event.MessageID != "" {
				source, err := replyMessage(ctx, client, j.conversation, event.MessageID)
				if err != nil && !ent.IsNotFound(err) {
					return nil, err
				}
				if source != nil {
					row.MessageID, row.ReplyTo = source.ID, source.ReplyTo
					row.Body = withComposerReferences(source.Body, source.ComposerContent)
					row.MessageKey = source.Key
					row.QuoteRef = messageReference(source)
					row.ChannelID, row.ChannelLabel, row.ChannelSource = source.ChannelID, source.ChannelLabel, source.ChannelSource
					row.CreatedAt, row.QuestionQuote, row.QuestionReplies = source.CreatedAt, source.QuestionQuote, source.QuestionReplies
					sources = append(sources, source)
				}
			}
			inputs = append(inputs, row)
		}
		files, err := messageBatchFiles(ctx, client, j.conversation, sources...)
		if err != nil {
			return nil, err
		}
		for index := range inputs {
			inputs[index].Attachments = files[inputs[index].MessageKey]
		}
	} else {
		messages, err := client.Message.Query().Where(message.HasTurnInputsWith(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(false))).
			Order(ent.Asc(message.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		files, err := messageBatchFiles(ctx, client, j.conversation, messages...)
		if err != nil {
			return nil, err
		}
		revised := make(map[string]bool)
		if len(messages) != 0 {
			keys := make([]string, 0, len(messages))
			for _, source := range messages {
				keys = append(keys, source.Key)
			}
			edits, err := client.Submission.Query().Where(submission.ConversationIDEQ(j.conversation),
				submission.KeyIn(keys...), submission.EditSourceTurnIDNEQ("")).Select(submission.FieldKey).Strings(ctx)
			if err != nil {
				return nil, err
			}
			for _, key := range edits {
				revised[key] = true
			}
		}
		for _, source := range messages {
			body, err := historyMessageBody(ctx, client, source, root)
			if err != nil {
				return nil, err
			}
			inputs = append(inputs, pendingRunInput{ID: source.Key, Role: source.Role, Body: body, ReplyTo: source.ReplyTo,
				Attachments: files[source.Key], ChannelID: source.ChannelID, ChannelLabel: source.ChannelLabel,
				ChannelSource: source.ChannelSource, QuestionQuote: source.QuestionQuote, QuestionReplies: source.QuestionReplies,
				CreatedAt: source.CreatedAt, MessageID: source.ID, MessageKey: source.Key, QuoteRef: messageReference(source), RevisedRequest: revised[source.Key]})
		}
	}
	for i := range inputs {
		if source := inputs[i].ChannelSource; source != nil {
			inputs[i].QuotedBody = source.QuotedText
			inputs[i].ChannelQuote = true
		}
		if inputs[i].ReplyTo == "" {
			continue
		}
		if isApprovalMessage(j.conversation, inputs[i].ID, inputs[i].ReplyTo) {
			command, err := approvalInput(ctx, client, j, inputs[i].ReplyTo)
			if err != nil {
				return nil, err
			}
			inputs[i].Body = command
			continue
		}
		quoted, err := replyMessage(ctx, client, j.conversation, inputs[i].ReplyTo)
		if err == nil {
			inputs[i].QuoteRef = messageReference(quoted)
			inputs[i].ChannelQuote = false
			inputs[i].QuotedBody, err = replyMessageText(quoted)
			if err != nil {
				return nil, err
			}
		} else if !ent.IsNotFound(err) {
			return nil, err
		}
	}
	return inputs, nil
}

func hasDeliveredInput(ctx context.Context, tx *ent.Tx, j job) (bool, error) {
	delivered, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true)).Exist(ctx)
	if err != nil || delivered || j.kind != "clara" {
		return delivered, err
	}
	return tx.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true)).Exist(ctx)
}

func (s *Service) deliverRunInput(ctx context.Context, tx *ent.Tx, j job, row pendingRunInput) error {
	if row.ResidentEventID != 0 {
		if err := tx.ResidentEvent.UpdateOneID(row.ResidentEventID).SetDelivered(true).Exec(ctx); err != nil {
			return err
		}
		if row.MessageID != 0 && (row.Role == "user" || row.Role == "channel") {
			count, err := tx.Message.Update().Where(messageBatchRows(row.MessageKey), message.DeliveryStateNEQ("read")).
				SetDeliveryState("read").Save(ctx)
			if err != nil {
				return err
			}
			if count > 0 {
				if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "message", row.ID); err != nil {
					return err
				}
			}
		}
	}
	if row.MessageID != 0 {
		if err := tx.TurnInput.Update().Where(turninput.TurnIDEQ(j.turn), turninput.MessageIDEQ(row.MessageID)).
			SetDelivered(true).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.Submission.Update().Where(submission.KeyEQ(row.ID)).SetStatus(submission.StatusDelivered).Exec(ctx)
}

func (s *Service) runWorkspaceFiles(j job, cwd func() string) agentfs.Files {
	return agentfs.Files{
		Store: s.Blobs, Devices: s.Devices, Account: j.account, LocalRoot: workspaceRoot(j.project), CwdSource: cwd,
		RemoteAllowed: j.remoteWorkspaceAllowed(), PlainMountPaths: j.kind == "ordinary",
		WorkspaceOptions: s.workspaceOptions(j),
	}
}

func (s *Service) shellWorkspace(j job, initial string, persist bool) (agentfs.Files, []tool.Tool) {
	var workspace atomic.Value
	root := workspaceRoot(j.project)
	workspace.Store(agentfs.WorkspaceCwd(initial, root))
	cwd := func() string { return workspace.Load().(string) }
	files := s.runWorkspaceFiles(j, cwd)
	namespace := agentfs.Namespace{Store: s.Blobs, Account: j.account, Root: root, WorkspaceOptions: files.WorkspaceOptions}
	return files, []tool.Tool{
		agentfs.BashTool(namespace, s.Devices, cwd, agentfs.CommandOptions{Remote: files.RemoteAllowed, FFmpegEnabled: s.FFmpegEnabled}),
		s.workspaceTool(j, cwd, func(value string) { workspace.Store(value) }, persist),
	}
}

func (s *Service) assembleTools(j job, checkpoints ...*checkpoint) ([]tool.Tool, func() string) {
	files, shell := s.shellWorkspace(j, j.cwd, j.tick == nil)
	cwd := files.CwdSource
	tools := files.Tools().All()
	tools = append(tools, tool.ReadOutput(), s.listStorageTrashTool(j), s.restoreStorageTrashTool(j))
	tools = append(tools, shell...)
	tools = append(tools, s.searchTool(j.account, j.conversation), s.listModelsTool(j.account))
	if !j.temporary {
		tools = append(tools, s.conversationSearchTool(j.account, j.conversation))
	}
	if j.kind == "clara" {
		tools = append(tools, s.Clara.messagingTools(j, cwd)...)
		tools = append(tools, s.faceExpressionTool(j))
		if j.tick == nil {
			tools = append(tools, skipReplyTool())
		}
	} else {
		tools = append(tools, s.sendFileTool(j, cwd))
	}
	tools = j.appendRecognitionTools(tools, files)
	var plan tool.PlanStore = persistentPlan{s: s, j: j}
	if j.tick != nil {
		plan = &tool.MemoryPlan{}
	}
	updatePlan := tool.UpdatePlan(plan)
	if j.planID != "" {
		updatePlan = tool.UpdateTrackedPlan(func(ctx context.Context, update tool.PlanUpdate) error {
			if len(checkpoints) == 0 {
				return ErrInvalid
			}
			return s.updateTrackedPlan(ctx, j, checkpoints[0], update)
		})
	}
	tools = append(tools, tool.GetPlan(plan), updatePlan)
	if s.Calendar != nil {
		tools = append(tools, s.calendarReadTools(j.account)...)
		tools = append(tools, s.calendarWriteTools(j)...)
	}
	tools = append(tools, j.web...)
	return tools, cwd
}

func (s *Service) stream(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
	return s.streamConversation(ctx, j, state, language, codingRole)
}

func (s *Service) streamConversation(ctx context.Context, j job, state *checkpoint, language model.LanguageModel, role agentRole) error {
	tools, cwd, err := s.prepareTools(ctx, &j, state)
	if err != nil {
		return err
	}
	return s.streamModel(ctx, j, state, language, tools, cwd, role)
}

func appendRunTools(j job, tools []tool.Tool, language model.LanguageModel, views *imageViewSession, editor *contextEditor, tasks *tool.TaskScope) []tool.Tool {
	if j.kind == "ordinary" {
		tools = append(tools, tool.QuestionTools()...)
	}
	if views.limits.supported {
		tools = append(tools, views.pdfReadTool(tasks))
	}
	tools = append(tools, editor.tools(language)...)
	closeAgent := tool.CloseAgent(tasks)
	if j.researchCleanup != nil {
		closeAgent = j.researchCleanup.closeAgent(tasks)
	}
	tools = append(tools, tool.SubagentTools(tasks, true)...)
	return append(tools, tool.SpawnAgent(tasks), tool.RunTask(tasks), tool.SendMessage(tasks), tool.FollowupTask(tasks),
		tool.WaitAgent(tasks), tool.ListAgents(tasks), closeAgent, tool.InterruptAgent(tasks))
}

func (s *Service) streamModel(ctx context.Context, j job, state *checkpoint, language model.LanguageModel, tools []tool.Tool, cwd func() string, role agentRole) error {
	defer j.mcp.close()
	ctx, desktops := device.MonitorDesktops(ctx, state.DevicePin)
	if j.tick != nil {
		desktops.OnMutation = s.tickDesktopMarker(j)
	}
	limits := s.Settings.Limits()
	ctx = core.WithToolLimits(ctx, core.ToolLimits{
		Timeout: limits.ToolTimeout, Parallel: limits.ParallelTools, TaskWait: limits.TaskWait,
		OutputBytes: limits.OutputBytes,
		Store:       conversationOutputs{db: s.DB, conversation: j.conversation},
	})
	ctx = tool.WithPlanMode(ctx, j.inPlanMode())
	details := role == codingRole
	imageViews := newImageViewSession(s.runWorkspaceFiles(j, cwd), s.ImageReferenceSecrets, j.conversation, "", imageModelLimits(language))
	tools = imageViews.appendTool(tools)
	terminals, terminalErr := s.terminalsFor(ctx, j, cwd)
	if terminalErr != nil {
		return terminalErr
	}
	tools = append(tools, terminals.Tools()...)
	var stepUsage model.Usage
	var currentPrompt requestPrompt
	var nextWindow json.RawMessage
	var childMemory atomic.Pointer[memoryChange]
	var automaticOperation string
	var startCompaction func(context.Context) error
	editor := &contextEditor{
		persist: func(rewrite *contextRewrite) error {
			next := *state
			next.Rewrite = rewrite
			if err := s.save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		compress: func(ctx context.Context, rewrite *contextRewrite, history []model.Message) ([]model.Message, error) {
			window, _ := prompt.LoadWindow(state.PromptWindow)
			p := currentPrompt
			p.rewrite = rewrite
			p.compactionRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
				s.emitCompactionRetry(ctx, j.conversation, rewrite.Operation, attempt, cause, delay)
			}
			result, err := p.prepare(ctx, language, history, window, true)
			return result.History, err
		},
	}
	if j.tick == nil {
		startCompaction = func(ctx context.Context) error {
			if automaticOperation != "" {
				return nil
			}
			var err error
			automaticOperation, err = s.startRunContextOperation(ctx, j, "compress")
			return err
		}
		editor.start = func(ctx context.Context, action string) (string, error) {
			return s.startRunContextOperation(ctx, j, action)
		}
		editor.fail = func(operation string) error {
			return s.DB.Write(ctx, func(tx *ent.Tx) error {
				return finishContextOperation(ctx, s.DB, tx, j.conversation, operation, "failed")
			})
		}
	}
	if state.Rewrite != nil {
		editor.replacement = state.Rewrite.History
		editor.prefix = state.Rewrite.Prefix
	}
	var steeringErr error
	drain := func() []model.Message {
		if steeringErr != nil || state.Complete || j.tick != nil {
			return nil
		}
		var input []model.Message
		stepJob := j
		stepJob.cwd = cwd()
		input, steeringErr = s.receive(ctx, stepJob, state)
		return input
	}
	effort := core.RuntimeEffort(language, j.runtimeMode, j.effort)
	var tasks *tool.TaskScope
	{
		names := make([]string, 0, len(tools))
		for _, item := range tools {
			names = append(names, item.Info().Name)
		}
		// The child model determines which visual tools are available.
		if !imageViews.limits.supported {
			names = append(names, imageViewToolName)
		}
		names = append(names, pdfInfoToolName, pdfPageToolName, "send_message")
		for _, t := range tool.SubagentTools(nil, false) {
			names = append(names, t.Info().Name)
		}
		defaultRole := generalRole
		if j.kind != "ordinary" {
			defaultRole = researcherRole
		}
		manager := tool.NewTaskManager(func(ctx context.Context, spec tool.TaskSpec, scope *tool.TaskScope) (tool.TaskSetup, error) {
			childRole := agentRole(spec.Role)
			if !childRole.subagent() || (childRole == generalRole && j.kind != "ordinary") || spec.ResumeSessionID != "" {
				return tool.TaskSetup{}, ErrInvalid
			}
			childLanguage, childEffort, err := s.selectTaskModel(ctx, j, language, spec)
			if err != nil {
				return tool.TaskSetup{}, err
			}
			childLimits := imageModelLimits(childLanguage)
			if childRole == pdfRole && !childLimits.supported {
				return tool.TaskSetup{}, errors.New("The PDF subagent requires a model that supports image inputs.")
			}
			var taskTools []tool.Tool
			var childWorkspace agentfs.Files
			childCwd := cwd()
			if loc := spec.Location; loc != nil {
				if loc.Folder == "" {
					return tool.TaskSetup{}, errors.New("location requires a folder")
				}
				target, err := agentfs.ResolveWorkspace(loc.Folder, childCwd, workspaceRoot(j.project))
				if err != nil {
					return tool.TaskSetup{}, err
				}
				if loc.Machine != "" && loc.Machine != target.Alias && loc.Machine != target.Scheme {
					return tool.TaskSetup{}, errors.New("select a workspace folder on the requested machine")
				}
				childCwd = target.String()
			}
			if j.inPlanMode() || childRole == generalRole || childRole == verifierRole {
				childWorkspace, taskTools = s.shellWorkspace(j, childCwd, false)
				taskTools = append(taskTools, terminals.Tools()...)
			} else {
				if spec.Location == nil {
					childCwd = agentfs.DefaultCwd
				}
				childWorkspace = agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.account, LocalRoot: workspaceRoot(j.project),
					CwdSource: func() string { return childCwd }, WorkspaceOptions: s.workspaceOptions(j)}
			}
			if childRole == generalRole && !j.inPlanMode() {
				childJob := j
				childJob.turn = j.turn + "/" + id.New("child")
				taskTools = append(taskTools, childWorkspace.Tools().All()...)
			} else if childRole != pdfRole || j.inPlanMode() {
				files := childWorkspace.Tools()
				taskTools = append(taskTools, files.Read(), files.List(), files.Stat(), files.Instructions(), files.Grep(), files.Glob(), files.Search())
			}
			childImages := newImageViewSession(childWorkspace, s.ImageReferenceSecrets, j.conversation, id.New("image"), childLimits)
			if childRole != verifierRole && childRole != pdfRole {
				taskTools = append(taskTools, tool.SendMessage(scope))
				taskTools = append(taskTools, tool.SubagentTools(scope, false)...)
			}
			var privateTools []string
			if childRole == pdfRole {
				childImages.files.RemoteAllowed = j.remoteWorkspaceAllowed()
				taskTools = append(taskTools, childImages.pdfTools()...)
				privateTools = []string{pdfInfoToolName, pdfPageToolName}
			} else {
				taskTools = append(taskTools, tool.ReadOutput(), s.searchTool(j.account, j.conversation), s.listStorageTrashTool(j))
				if s.Calendar != nil {
					taskTools = append(taskTools, s.calendarReadTools(j.account)...)
				}
				taskTools = append(taskTools, j.web...)
				taskTools = j.mcp.appendSearch(taskTools, childRole)
				taskTools = j.appendRecognitionTools(taskTools, childWorkspace)
				taskTools = childImages.appendTool(taskTools)
				if childLimits.supported {
					privateTools = []string{imageViewToolName}
				}
			}
			retryAttempt := 0
			waitingToRetry := false
			childModel := runModel{LanguageModel: childLanguage, start: func(ctx context.Context) (context.Context, error) {
				if waitingToRetry {
					s.emitModelRetry(ctx, j, modelRetryStatus{Scope: "task", ScopeID: spec.Name})
					waitingToRetry = false
				}
				return ctx, ctx.Err()
			}}
			captureChild := func(ctx context.Context, _ model.Message) (json.RawMessage, error) {
				input, _, err := s.captureInputContext(ctx, j, childWorkspace.CwdSource(), 0, false)
				if err != nil {
					return nil, err
				}
				if memory := childMemory.Load(); memory != nil {
					input.Fragments = append(input.Fragments, memory.fragment())
				}
				return json.Marshal(input)
			}
			prepareChild := func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
				retryAttempt = 0
				if len(privateTools) > 0 {
					ctx = relay.WithPrivateResponseTool(ctx, privateTools...)
				}
				access, err := s.activeKnowledgeAccess(ctx, j)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				access.writable = access.writable && childRole == generalRole && !j.inPlanMode()
				private := j.privateFilesUsed(childImages)
				if private {
					imageViews.privateUsed.Store(true)
					ctx = relay.WithoutRequestBodyLogging(ctx)
				}
				history := redactImageCalls(step.Messages)
				window, _ := prompt.LoadWindow(step.ContextState)
				frozen := window.Snapshot
				inputs := make([]prompt.InputSnapshot, len(step.Inputs))
				for i, saved := range step.Inputs {
					if err := json.Unmarshal(saved.Data, &inputs[i]); err != nil {
						return ctx, core.PrepareStepResult{}, err
					}
					inputs[i].At = saved.At
					frozen = inputs[i].Fragments
				}
				available := scope.PromptTools(j.mcp.loaded(taskTools, history, childRole))
				childPrompt, err := s.modelPrompt(ctx, j, childRole, childWorkspace.CwdSource(), available, scope, frozen)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if err := s.appendKnowledgePrompt(ctx, j, &childPrompt, access); err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				childPrompt.privateImage = private
				childPrompt.onCompaction = scope.ReportCompaction
				childPrompt.inputs = inputs
				childPrompt.projectMedia = func(messages []model.Message) ([]model.Message, error) {
					messages, viewed := childImages.project(ctx, childPrompt, step.StepNumber, messages)
					if childImages.privateUsed.Load() {
						imageViews.privateUsed.Store(true)
					}
					if len(viewed) != 0 {
						ctx = relay.WithoutRequestBodyLogging(ctx)
					}
					return messages, ctx.Err()
				}
				result, err := childPrompt.prepare(ctx, childLanguage, history, window, false)
				return agentfs.WithTimezone(relay.WithModelCall(ctx), childPrompt.timezone), result, err
			}
			return tool.TaskSetup{Provider: childLanguage.Provider(), ModelName: childLanguage.Model(), RuntimeMode: j.runtimeMode, Effort: childEffort, Model: childModel, Tools: taskTools, MaxRetries: new(modelRetryLimit),
				OnRetry: func(ctx context.Context, err *core.ProviderError, delay time.Duration) {
					retryAttempt++
					waitingToRetry = true
					status := retryStatus(retryAttempt, delay, err)
					status.Scope, status.ScopeID = "task", spec.Name
					s.emitModelRetry(ctx, j, status)
				},
				PrepareStep: prepareChild, CaptureInput: captureChild}, nil
		}, limits.TaskConcurrency, 1)
		tasks = manager.Scope(ctx, j.turn, tool.ScopeOptions{DefaultRole: string(defaultRole), AllowedTools: names, ResolveSource: conversationSource(s.DB.Client, j.conversation), History: func() []model.Message {
			return slices.Clone(redactImageCalls(state.History))
		},
			OnJoin: func(active bool) {
				kind := "task.wait"
				if !active {
					kind = "task.wait_end"
				}
				_ = s.emitRunning(ctx, j, kind, "")
			},
			Event: func(ctx context.Context, e tool.TaskEvent) error {
				if !details && e.ScriptID == "" {
					return nil
				}
				return s.emitRunning(ctx, j, "team", promptJSON(e))
			},
			Usage: func(ctx context.Context, usage model.Usage) error {
				return s.DB.Write(ctx, func(tx *ent.Tx) error {
					if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
						return err
					}
					return recordUsage(ctx, tx, j.account, usage)
				})
			},
			Publish: func(ctx context.Context, info tool.TaskInfo) error {
				if info.Status == "completed" || info.Status == "failed" || info.Status == "cancelled" {
					s.emitModelRetry(ctx, j, modelRetryStatus{Scope: "task", ScopeID: info.Name})
				}
				return s.emitRunning(ctx, j, "task", info.Name+" · "+info.Status)
			}})
		defer func() {
			wait := ctx
			if j.researchCleanup == nil {
				wait = context.WithoutCancel(ctx)
			}
			cleanup, cancel := context.WithTimeout(wait, 5*time.Second)
			defer cancel()
			if j.researchCleanup == nil {
				_ = tasks.Close(cleanup)
				return
			}
			closeTaskScope := func(cleanup context.Context) (tool.Result, error) {
				return tool.Result{}, tasks.Close(cleanup)
			}
			_, _ = j.researchCleanup.run(cleanup, closeTaskScope)
		}()
	}
	tools = appendRunTools(j, tools, language, imageViews, editor, tasks)
	runtime := s.turnRuntime(ctx, j, state, tasks)
	if j.runtimeMode == core.Persistent && !runtime.Planning {
		tools = append(tools, runtime.Sleep())
	}
	var options model.ProviderOptions
	if effort != "" {
		options.ReasoningEffort = model.ReasoningEffortOption(model.ReasoningEffort(effort))
	}
	var toolCalls sync.Map
	sequenceFor := func(id string) int64 {
		value, _ := toolCalls.Load(id)
		sequence, _ := value.(int64)
		return sequence
	}
	progressSaved := false
	var reasoning *relay.ReasoningCapture
	var stepNumber int
	var stepStarted time.Time
	var stepReplyInput *ent.Message
	var stepHasSkipReply, stepHasMessageSend bool
	var lastLocalToolCall string
	stopPreview := func() {}
	defer func() { stopPreview() }()
	attempt := 0
	providerToolIDs := make(map[string]struct{})
	var recoveryAlreadyBlocked bool
	startAttempt := func(attemptCtx context.Context) (context.Context, error) {
		stopPreview()
		reasoning = nil
		if err := s.checkTickForeground(attemptCtx, j); err != nil {
			return attemptCtx, err
		}
		if err := s.startModelAttempt(attemptCtx, j); err != nil {
			return attemptCtx, err
		}
		if details && !state.PrivateImage {
			attemptCtx, reasoning = relay.CaptureReasoning(attemptCtx)
			stopPreview = s.watchReasoningPreview(attemptCtx, j, reasoning)
		}
		return attemptCtx, nil
	}
	engine := core.NewAgent(runModel{LanguageModel: language, start: startAttempt}, core.WithTools(tools...))
	call := core.AgentStreamCall{
		CodeMode: &core.CodeMode{Subagents: tasks, Recover: s.recoverSubagent(j), Pending: state.Script, Save: func(_ context.Context, raw json.RawMessage) error {
			state.Script = raw
			return s.save(ctx, j, state)
		}},
		ProviderOptions: options,
		Messages:        state.History,
		Steer:           drain,
		MaxRetries:      new(modelRetryLimit),
		// Each request opens a new timeline with its own reasoning capture.
		OnStreamReset: func() error { return nil },
		OnRetry: func(err *core.ProviderError, delay time.Duration) {
			attempt++
			s.emitModelRetry(ctx, j, retryStatus(attempt, delay, err))
		},
		OnModelError: func(err error, replayable bool) {
			var persistence *checkpointError
			state.ModelReplayable = new(replayable && !errors.As(err, &persistence))
		},
		OnStepStart: func(step int) error {
			attempt = 0
			clear(providerToolIDs)
			recoveryAlreadyBlocked = state.RecoveryBlocked
			state.ModelReplayable = new(false)
			stepNumber, stepStarted = step, time.Now()
			s.Log.DebugContext(ctx, "agent model step started", "step", step)
			return nil
		},
		PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			if steeringErr != nil {
				return ctx, core.PrepareStepResult{}, steeringErr
			}
			if imageViews.limits.supported {
				ctx = relay.WithPrivateResponseTool(ctx, imageViewToolName, pdfReadToolName)
			}
			if j.kind == "clara" {
				if err := RequirePersonalAgent(ctx, s.DB.Client, j.account); err != nil {
					state.ModelReplayable = new(true)
					return ctx, core.PrepareStepResult{}, err
				}
			}
			access, err := s.activeKnowledgeAccess(ctx, j)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			state.PrivateImage = state.PrivateImage || j.privateFilesUsed(imageViews)
			if state.PrivateImage {
				ctx = relay.WithoutRequestBodyLogging(ctx)
			}
			history := redactImageCalls(step.Messages)
			window, _ := prompt.LoadWindow(state.PromptWindow)
			remapped := false
			if rewrite := state.Rewrite; rewrite != nil && len(rewrite.Anchors) == rewrite.Prefix+1 && window.Matches(history) {
				window, err = window.Remap(rewrite.History, rewrite.Anchors)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				remapped = true
			}
			history, rewritten := editor.prepare(history)
			if role == residentRole && j.tick == nil {
				stepReplyInput, err = s.Clara.latestReplyInput(ctx, j)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				accepted, err := s.Clara.replyAccepted(ctx, j, state, stepReplyInput)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if state.ReplyAcceptedFor == nil {
					acceptedFor := int64(0)
					if accepted && stepReplyInput != nil {
						acceptedFor = stepReplyInput.ID
					}
					state.ReplyAcceptedFor = &acceptedFor
				}
			}
			frozen := window.Snapshot
			if n := len(state.PendingContext); n > 0 {
				frozen = state.PendingContext[n-1].Fragments
			}
			p, err := s.modelPrompt(ctx, j, role, cwd(), j.mcp.loaded(tools, history, role), tasks, frozen)
			if err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			if err := s.appendKnowledgePrompt(ctx, j, &p, access); err != nil {
				return ctx, core.PrepareStepResult{}, err
			}
			p.fragments = runtime.Step(p.fragments, history)
			p.privateImage = state.PrivateImage
			p.inputs = slices.Clone(state.PendingContext)
			for i := range p.inputs {
				p.inputs[i].At = max(0, p.inputs[i].At-len(step.Messages)+len(history))
			}
			if j.importantMemoryAllowed() {
				prior := memoryFromWindow(window)
				p.memory = translateMemoryChanges(state.PendingMemory, len(step.Messages)-len(history))
				memory := prior
				if len(p.memory) > 0 {
					memory = p.memory[len(p.memory)-1]
				}
				if rewritten && !remapped && prior.Digest != "" && (len(p.memory) == 0 || p.memory[0].At > 0) {
					p.memory = append([]memoryChange{prior}, p.memory...)
				}
				if memory.Digest == "" {
					childMemory.Store(nil)
				} else {
					memory.At = 0
					childMemory.Store(&memory)
				}
			}
			currentPrompt = p
			// Tools run after the assembled window is saved. Their context rewrites
			// must use the saved anchors rather than replaying pending changes.
			currentPrompt.memory, currentPrompt.inputs = nil, nil
			p.pendingInputs = state.PendingInputs
			p.startCompaction = startCompaction
			p.compactionRetry = func(ctx context.Context, attempt int, cause *core.ProviderError, delay time.Duration) {
				s.emitCompactionRetry(ctx, j.conversation, automaticOperation, attempt, cause, delay)
			}
			if rewritten && !remapped {
				// Checkpoints created before anchor maps retain the latest memory above.
				window = prompt.Window{}
			}
			p.projectMedia = func(messages []model.Message) ([]model.Message, error) {
				messages, viewed := imageViews.project(ctx, p, step.StepNumber, messages)
				state.PrivateImage = state.PrivateImage || j.privateFilesUsed(imageViews)
				final, hasImages, err := s.attachInputImages(ctx, j, imageViews.limits, p, messages, viewed)
				if len(viewed) != 0 || hasImages {
					ctx = relay.WithoutRequestBodyLogging(ctx)
				}
				return final, err
			}
			result, err := p.prepare(ctx, language, history, window, false)
			if err != nil {
				state.ModelReplayable = new(relay.DiagnoseFailure(err).Code != "")
				return ctx, core.PrepareStepResult{}, err
			}
			if result.History == nil && rewritten {
				result.History = history
			}
			if result.History != nil {
				editor.observe(result.History)
			}
			nextWindow = result.ContextState
			return agentfs.WithTimezone(relay.WithModelCall(ctx), p.timezone), result, nil
		},
		OnHistory: func(history []model.Message) error {
			var toolOperation string
			if state.Rewrite != nil {
				toolOperation = state.Rewrite.Operation
			}
			next := *state
			next.Rewrite, next.History, next.PromptWindow = nil, history, nextWindow
			next.PendingMemory, next.PendingContext = nil, nil
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				if err := writeCheckpoint(ctx, s.DB, tx, j, &next); err != nil {
					return err
				}
				for _, operation := range []string{toolOperation, automaticOperation} {
					if operation != "" {
						if err := finishContextOperation(ctx, s.DB, tx, j.conversation, operation, "completed"); err != nil {
							return err
						}
					}
				}
				return nil
			}); err != nil {
				return err
			}
			*state = next
			automaticOperation = ""
			return nil
		},
		OnContextState: func(window json.RawMessage) error {
			if bytes.Equal(state.PromptWindow, window) && len(state.PendingMemory) == 0 && len(state.PendingContext) == 0 {
				return nil
			}
			next := *state
			next.PromptWindow, next.PendingMemory, next.PendingContext = window, nil, nil
			if err := s.save(ctx, j, &next); err != nil {
				return err
			}
			*state = next
			return nil
		},
		OnChunk: func(part model.StreamPart) error {
			if j.tick != nil {
				if _, ok := providerToolPart(part); ok {
					j.tick.effectStarted = true
				}
			}
			if j.kind == "ordinary" {
				if id, ok := providerToolPart(part); ok {
					providerToolIDs[id] = struct{}{}
					if !state.RecoveryBlocked {
						if err := s.recordProviderToolBoundary(ctx, j, state); err != nil {
							return err
						}
					}
				}
			}
			if part.Type == model.StreamPartTypeFinish {
				stepUsage = part.Usage
				state.StagedFinal = part.FinishReason == model.FinishReasonStop
			}
			if details && part.Type == model.StreamPartTypeTextDelta && part.Delta != "" {
				return s.emitRunning(ctx, j, "text.delta", part.Delta)
			}
			return nil
		},
		OnModelMessages: func(messages []model.Message) error {
			messages = pairedProviderTools(messages)
			firstToolBoundary := false
			if j.kind == "ordinary" && toolExchange(messages) {
				firstToolBoundary = state.ToolBoundary == nil || !*state.ToolBoundary
				state.ToolBoundary = new(true)
				if !recoveryAlreadyBlocked && len(providerToolIDs) > 0 && providerToolsSaved(messages, providerToolIDs) {
					state.RecoveryBlocked = false
				}
			}
			state.PendingInputs = 0
			state.StagedReplyInputID = 0
			if stepReplyInput != nil {
				state.StagedReplyInputID = stepReplyInput.ID
			}
			stepHasSkipReply, stepHasMessageSend, lastLocalToolCall = false, false, ""
			readTools := make(map[string]bool)
			for _, item := range currentPrompt.tools {
				info := item.Info()
				if info.Effect == tool.EffectRead {
					readTools[info.Name] = true
				}
			}
			state.ReadCalls = make(map[string]bool)
			for _, message := range messages {
				for _, part := range message.Content {
					call, ok := model.AsMessagePart[model.ToolCallPart](part)
					if !ok || call.ProviderExecuted {
						continue
					}
					delivery := deliveryName(call)
					stepHasSkipReply = stepHasSkipReply || delivery == skipReplyToolName
					stepHasMessageSend = stepHasMessageSend || delivery == "message_send"
					lastLocalToolCall = call.ToolCallID
					if readTools[call.ToolName] {
						state.ReadCalls[call.ToolCallID] = true
					}
				}
			}
			if state.PrivateImage {
				messages = redactImageReasoning(messages, 0)
			}
			state.Staged, state.Results, state.Effects = messages, make(map[string]model.Message), make(map[string]bool)
			toolCalls.Clear()
			var progress string
			if details {
				stopPreview()
				if !state.StagedFinal {
					progress = toolProgress(messages)
				}
			}
			progressSaved = progress != ""
			if j.tick != nil && lastLocalToolCall != "" {
				if err := s.checkTickTools(ctx, j, stepUsage, true); err != nil {
					return err
				}
			}
			return s.DB.Write(ctx, func(tx *ent.Tx) error {
				if err := writeCheckpoint(ctx, s.DB, tx, j, state); err != nil {
					return err
				}
				if firstToolBoundary {
					if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, ToolBoundaryEvent, ""); err != nil {
						return err
					}
				}
				if err := recordContextUsage(ctx, tx, j, stepUsage); err != nil {
					return err
				}
				if !details {
					return nil
				}
				if reasoning != nil && !state.PrivateImage {
					if err := s.saveReasoningText(ctx, tx, j, reasoning.Text()); err != nil {
						return err
					}
				}
				if err := clearReasoningPreview(ctx, tx.Client(), j.turn); err != nil {
					return err
				}
				if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "model.end", ""); err != nil {
					return err
				}
				if progressSaved {
					return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "progress", progress)
				}
				return nil
			})
		},
		OnToolOutput: func(id string, offset int64, chunk string) error {
			sequence := sequenceFor(id)
			if sequence == 0 {
				return nil
			}
			return s.emitRunning(context.WithoutCancel(ctx), j, "tool.output", promptJSON(ToolActivity{Call: sequence, Offset: offset, Delta: chunk}))
		},
		OnToolCall: func(call model.ToolCallContent) error {
			if tool.IsQuestion(call.ToolName) && state.StagedQuestionUsage == nil {
				state.StagedQuestionUsage = new(stepUsage)
			}
			if call.ToolName == faceExpressionToolName || call.ToolName == skipReplyToolName {
				return nil
			}
			if j.tick != nil || tool.IsQuestion(call.ToolName) {
				return nil
			}
			sequence, err := s.recordToolCall(ctx, j, call)
			if err == nil {
				toolCalls.Store(call.ToolCallID, sequence)
			}
			return err
		},
		AuthorizeTool: func(toolCtx context.Context, info model.ToolInfo, call model.ToolCall) error {
			if state.Complete {
				return errors.New("the run has already finished")
			}
			// Parallel reads do not participate in reply delivery.
			if role == residentRole && (info.Name == skipReplyToolName || info.Name == "message_send") {
				stepHasSkipReply = stepHasSkipReply || info.Name == skipReplyToolName
				stepHasMessageSend = stepHasMessageSend || info.Name == "message_send"
				if stepHasSkipReply && stepHasMessageSend {
					return errors.New("choose either sending a message or skipping the reply in this step")
				}
			}
			if info.Name == skipReplyToolName {
				if call.ID != lastLocalToolCall && !strings.HasPrefix(call.ID, lastLocalToolCall+"/") {
					return errors.New("skip_reply must follow all other tool calls")
				}
				var in skipReplyInput
				if err := json.Unmarshal([]byte(call.Input), &in); err != nil {
					return errors.New("invalid skip_reply parameters")
				}
				input, err := s.Clara.latestReplyInput(toolCtx, j)
				if err != nil {
					return err
				}
				if input == nil || stepReplyInput == nil || input.ID != stepReplyInput.ID || in.MessageID != messageReference(input) {
					return errors.New("skip_reply requires the latest received message ID")
				}
				accepted, err := s.Clara.replyAccepted(toolCtx, j, state, input)
				if err != nil {
					return err
				}
				if accepted {
					return errors.New("a reply to this message has already been accepted")
				}
				return nil
			}
			if j.inPlanMode() {
				if err := tool.PlanExploration(toolCtx, info, call); err != nil {
					return err
				}
			}
			if j.tick != nil && info.Effect != tool.EffectRead && tickToolMayNeedRecovery(call) {
				j.tick.effectStarted = true
			}
			if j.planID != "" && info.Name == "update_plan" {
				return nil
			}
			if info.Effect == tool.EffectRead || tool.TerminalTool(info.Name) || localTaskTool(info.Name) || tool.IsQuestion(info.Name) || info.Name == "compress_context" || info.Name == "fold_context" ||
				(info.Name == faceExpressionToolName && info.Effect == tool.EffectInteraction) {
				return nil
			}
			if j.tick != nil && !tickToolMayNeedRecovery(call) {
				return nil
			}
			state.Effects[call.ID] = true
			return s.save(ctx, j, state)
		},
		OnToolResult: func(result model.ToolResultContent) error {
			if result.ProviderExecuted {
				return nil
			}
			if state.Results == nil {
				return nil
			}
			if j.privateFilesUsed(imageViews) {
				state.PrivateImage = true
			}
			saved := model.ToolResultPart{ToolCallID: result.ToolCallID, Output: result.Result, ClientMetadata: result.ClientMetadata}
			state.saveToolResult(saved)
			if result.ToolName == "codemode" {
				state.Script = nil
			}
			if desktops.Failure().Reason == device.DesktopOutcomeUnknown {
				return s.recordDesktopInterruption(ctx, j, state, sequenceFor(result.ToolCallID), result, stepUsage)
			}
			if j.tick != nil {
				if err := s.checkTickTools(ctx, j, stepUsage, false); err != nil {
					return err
				}
			}
			switch result.ToolName {
			case "message_send":
				state.recordAcceptedReply(saved)
			case skipReplyToolName:
				if result.StopTurn {
					state.Complete, state.Final = true, ""
				}
			}
			if sequence := sequenceFor(result.ToolCallID); sequence != 0 {
				return s.DB.Write(ctx, func(tx *ent.Tx) error {
					if err := writeCheckpoint(ctx, s.DB, tx, j, state); err != nil {
						return err
					}
					return recordToolResult(ctx, s.DB, tx, j, sequence, result)
				})
			}
			return s.save(ctx, j, state)
		},
		OnStepFinish: func(step core.StepResult) error {
			failure := desktops.Failure()
			desktops.ResetBatch()
			var waiting bool
			messages := pairedProviderTools(step.Messages)
			if state.PrivateImage {
				messages = redactImageReasoning(messages, 0)
			}
			state.History = append(state.History, messages...)
			state.clearStaged()
			var text strings.Builder
			for _, part := range step.Content {
				if value, ok := model.AsContentType[model.TextContent](part); ok {
					text.WriteString(value.Text)
				}
			}
			if !state.Complete && (!details || text.Len() > 0) {
				state.Final = text.String()
			}
			state.Complete = state.Complete || step.FinishReason == model.FinishReasonStop
			batch := tool.CollectQuestions(messages)
			if batch != nil && batch.Sync {
				state.pauseForQuestions(batch)
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
					return err
				}
				if state.Runtime != nil && state.Runtime.WakeAt > 0 {
					pending, err := hasWaitingInput(ctx, tx.Client(), j.turn)
					if err != nil {
						return err
					}
					if pending {
						if err := s.wakeRuntime(ctx, tx, j, state.Runtime); err != nil {
							return err
						}
					} else if err := tx.Run.UpdateOneID(j.turn).SetWakeAt(state.Runtime.WakeAt).Exec(ctx); err != nil {
						return err
					}
				}
				if batch == nil && !state.Complete && (state.Runtime == nil || state.Runtime.WakeAt == 0) {
					var err error
					waiting, err = s.waitForDesktop(ctx, tx, j, state, failure)
					if err != nil {
						return err
					}
				}
				if err := writeCheckpoint(ctx, s.DB, tx, j, state); err != nil {
					return err
				}
				if batch != nil && !batch.Sync {
					if err := postQuestions(ctx, s.DB, tx, j, batch); err != nil {
						return err
					}
				}
				if err := recordUsage(ctx, tx, j.account, step.Usage); err != nil {
					return err
				}
				return nil
			}); err != nil {
				return err
			}
			if details && !state.Complete && !progressSaved && text.Len() > 0 {
				if err := s.emitRunning(ctx, j, "step.text", text.String()); err != nil {
					return err
				}
			}
			var marker string
			if details && state.Complete {
				marker = "final"
			}
			s.Log.DebugContext(ctx, "agent model step finished", "step", stepNumber, "duration", time.Since(stepStarted),
				"input_tokens", step.Usage.InputTokens, "output_tokens", step.Usage.OutputTokens)
			if err := s.emitRunning(ctx, j, "step", marker); err != nil {
				return err
			}
			if waiting || state.Runtime != nil && state.Runtime.WakeAt > 0 {
				return errSleeping
			}
			return nil
		},
	}
	runtime.Bind(&call)
	tool.BindQuestions(&call)
	result, err := engine.Stream(ctx, call)
	if steeringErr != nil {
		state.ModelReplayable = new(false)
	}
	return errors.Join(err, steeringErr, result.CompletionError())
}

func (s *Service) saveReasoningText(ctx context.Context, tx *ent.Tx, j job, text string) error {
	const batchBytes = 16 << 10
	for len(text) > 0 {
		end := min(len(text), batchBytes)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		if err := insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "reasoning.text", text[:end]); err != nil {
			return err
		}
		text = text[end:]
	}
	return nil
}

func (s *Service) complete(ctx context.Context, j job, state *checkpoint) (bool, error) {
	var done bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
			return err
		}
		done = true
		return finishTurn(ctx, s.DB, tx, j, state, "completed", "")
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", "completed")
	}
	return done, err
}

func (s *Service) finish(ctx context.Context, j job, state *checkpoint, status, detail string) error {
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.account); err != nil {
			return err
		}
		return finishTurn(write, s.DB, tx, j, state, status, detail)
	})
	if err == nil {
		s.Log.DebugContext(ctx, "agent run finished", "status", status)
	}
	return err
}

func finishTurn(ctx context.Context, db *store.Store, tx *ent.Tx, j job, state *checkpoint, status, detail string) error {
	return finishTurnForState(ctx, db, tx, j, state, status, detail, run.StateRunning)
}

func finishTurnForState(ctx context.Context, db *store.Store, tx *ent.Tx, j job, state *checkpoint, status, detail string, expected run.State) error {
	if err := writeCheckpointForState(ctx, db, tx, j, state, expected); err != nil {
		return err
	}
	operationStatus := status
	if status == "completed" {
		operationStatus = "interrupted"
	}
	if err := finishRunContextOperations(ctx, db, tx, j.conversation, j.turn, "", operationStatus); err != nil {
		return err
	}
	current, err := tx.Run.Get(ctx, j.turn)
	if err != nil {
		return err
	}
	resident := current.Kind == run.KindClara
	if resident {
		if err := recoverReviews(ctx, tx, j, status); err != nil {
			return err
		}
	}
	resumable := status == "failed" && state.ModelReplayable != nil && *state.ModelReplayable
	if !resumable {
		if err := blob.DiscardChatOutputs(ctx, tx, j.account, j.conversation); err != nil {
			return err
		}
	}
	if state.Final != "" && !resident && !resumable {
		var proposal Proposal
		var isProposal bool
		if j.inPlanMode() && status == "completed" {
			proposal, isProposal = ParseProposal(state.Final)
		}
		key := answerMessageKey(j.turn)
		reply, err := tx.Message.Create().SetKey(key).SetConversationID(j.conversation).SetTurnID(j.turn).
			SetRole("assistant").SetBody(state.Final).SetCreatedAt(now()).SetPlanProposal(isProposal).Save(ctx)
		if err != nil {
			return err
		}
		if isProposal {
			if _, err := discardPendingPlans(ctx, tx, j.conversation); err != nil {
				return err
			}
			if _, err := persistProposal(ctx, db, tx, reply, proposal.Markdown); err != nil {
				return err
			}
		}
		if status == "completed" && strings.TrimSpace(state.Final) != "" {
			pending, err := tx.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(j.conversation),
				conversationtitlejob.TurnIDIsNil()).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if pending != nil {
				input, err := tx.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.RoleIn("user", "channel"),
					message.HasTurnInputsWith(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true))).
					Order(ent.Asc(message.FieldID)).First(ctx)
				if err != nil && !ent.IsNotFound(err) {
					return err
				}
				if input != nil && len(input.QuestionReplies) > 0 {
					// A question-only first turn leaves the title job for the first final reply.
					input, err = tx.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.RoleIn("user", "channel"),
						message.HasTurnInputsWith(turninput.DeliveredEQ(true))).Order(message.ByID()).First(ctx)
					if err != nil {
						return err
					}
				}
				if input != nil {
					update := tx.ConversationTitleJob.UpdateOneID(pending.ID).SetTurnID(j.turn).SetMessageID(input.ID)
					if state.PrivateImage {
						update.SetPrivate(true)
					}
					if err := update.Exec(ctx); err != nil {
						return err
					}
				}
			}
		}
	}

	finish := tx.Run.UpdateOneID(j.turn).SetState(run.State(status)).SetError(detail).SetFinishedAt(now())
	if current.WaitingDeviceID != "" || state.DeviceUnknown {
		finish.SetWaitingDeviceID("").SetWaitingDeviceSession("")
		db.NotifyAccountActivityAfterCommit(tx, j.account)
	}
	if status == "completed" && resident {
		finish.ClearCheckpoint()
	}
	if err := finish.Exec(ctx); err != nil {
		return err
	}
	if err := finishPlanRun(ctx, db, tx, current, state, status); err != nil {
		return err
	}
	floor, err := tx.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("text.delta")).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	if status == "failed" && floor != 0 && !resident {
		if err := saveFailedModelPreview(ctx, db, tx, j); err != nil {
			return err
		}
	}
	chat, err := tx.Conversation.Get(ctx, j.conversation)
	if err != nil {
		return err
	}
	update := tx.Conversation.UpdateOneID(j.conversation).SetStreamFloor(max(chat.StreamFloor, floor))
	if !chat.QueuePaused && status != "completed" {
		pendingEdit, err := pendingTurnEditExists(ctx, tx.Client(), j.conversation)
		if err != nil {
			return err
		}
		if !pendingEdit {
			update.SetQueuePaused(true)
		}
	}
	if err := update.Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.turn), event.KindIn("text.delta", "reasoning.preview", ModelRetryEvent, ModelRetryEndEvent)).Exec(ctx); err != nil {
		return err
	}
	if status == "completed" && state.Questions != nil {
		if err := postQuestions(ctx, db, tx, j, state.Questions); err != nil {
			return err
		}
	} else {
		if err := finishDelegations(ctx, db, tx, j.turn, status, state.Final, detail, state.ContinuationSequence, recoveryHistory(state.History, j.turn)...); err != nil {
			return err
		}
		if err := cancelSynchronousQuestions(ctx, db, tx, j); err != nil {
			return err
		}
	}
	if err := releaseInputs(ctx, db, tx, j); err != nil {
		return err
	}
	change, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.conversation, TurnID: j.turn, Kind: "state", Body: status, CreatedAt: now(),
	})
	if err != nil {
		return err
	}
	if status == "failed" && current.Kind == run.KindOrdinary && !chat.Temporary {
		return recordExecutionFeedback(ctx, tx, chat, change, detail)
	}
	return nil
}

func modelCompactor(language model.LanguageModel) prompt.Compactor {
	compact := prompt.Compactor{BudgetBytes: 1 << 20}
	if language != nil {
		compact.Model = contextCompactionModel{LanguageModel: language}
	}
	if limits, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		window, output, _ := limits.ModelLimits()
		if window > output {
			compact.BudgetBytes = relay.MaxRequestBodyBytes / 2
			compact.BudgetTokens = window - output
			compact.TriggerTokens = max(1, window-window/10)
		}
		if projection, ok := language.(interface {
			Project([]model.Message) []model.Message
		}); ok {
			compact.Project = projection.Project
		}
	}
	return compact
}
