package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/blob"
	store "clara/internal/store/cloud"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
	entsql "entgo.io/ent/dialect/sql"
)

type persistentPlan struct {
	s *Service
	j job
}

func (p persistentPlan) GetPlan(ctx context.Context) (tool.PlanState, error) {
	var plan tool.PlanState
	if p.j.planID != "" {
		row, err := p.s.DB.ConversationPlan.Get(ctx, p.j.planID)
		if err != nil {
			return plan, err
		}
		if len(row.Checklist) == 0 {
			return plan, nil
		}
		return plan, json.Unmarshal(row.Checklist, &plan)
	}
	row, err := p.s.DB.Event.Query().Where(event.ConversationIDEQ(p.j.conversation), event.KindEQ("plan")).
		Order(ent.Desc(event.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal([]byte(row.Body), &plan)
}

func (p persistentPlan) SetPlan(ctx context.Context, plan tool.PlanState) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return p.s.emitRunning(ctx, p.j, "plan", string(raw))
}

func (s *Service) SetPlanMode(ctx context.Context, account, conversation string, enabled bool) error {
	var stopping job
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		item, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if item.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if item.Archived {
			return ErrArchived
		}
		if item.PlanMode && !enabled {
			active, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), run.PlanIDNEQ(""), activeRunState()).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if active != nil {
				j := job{turn: active.ID, conversation: conversation, account: account, kind: string(item.Kind), planID: active.PlanID}
				if active.State == run.StateQueued {
					if err := s.stopQueuedTurn(ctx, tx, j); err != nil {
						return err
					}
				} else {
					if err := s.beginTurnStop(ctx, tx, j, active.State); err != nil {
						return err
					}
					stopping = j
				}
			}
		}
		if err := tx.Conversation.UpdateOneID(conversation).SetPlanMode(enabled).Exec(ctx); err != nil {
			return err
		}
		if item.PlanMode != enabled {
			store.MarkChangeAfterCommit(ctx, tx)
		}
		if !item.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return insertEvent(ctx, s.DB, tx, conversation, "", "mode", "")
	})
	if err == nil && stopping.turn != "" {
		s.cancelStoppingTurn(stopping)
	}
	return err
}

type historySource struct {
	window  prompt.Window
	version int64
	history []model.Message
}

func readHistory(ctx context.Context, tx *ent.Tx, conversation string) (historySource, error) {
	value, err := workingContext(ctx, tx.Client(), conversation)
	if err != nil {
		return historySource{}, err
	}
	source := historySource{version: value.Version}
	if err := json.Unmarshal(value.History, &source.history); err != nil {
		return source, err
	}
	source.history = removeLegacyPrompt(source.history)
	window, err := prompt.LoadWindow(value.PromptWindow)
	if err != nil {
		return historySource{}, err
	}
	if window.Matches(source.history) {
		source.window = window
	}
	return source, nil
}

func workingContext(ctx context.Context, client *ent.Client, conversation string) (*ent.AgentContext, error) {
	return client.AgentContext.Query().Where(agentcontext.ConversationIDEQ(conversation)).Only(ctx)
}

func (s *Service) Branch(ctx context.Context, account, conversation, title, messageID string) (*ent.Conversation, error) {
	return s.BranchWithTitlePrefix(ctx, account, conversation, title, messageID, "")
}

func (s *Service) BranchWithTitlePrefix(ctx context.Context, account, conversation, title, messageID, titlePrefix string) (*ent.Conversation, error) {
	var out *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		source, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if source.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if source.Temporary {
			return ErrTemporaryConversation
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		title = strings.TrimSpace(title)
		if title == "" {
			if strings.TrimSpace(titlePrefix) == "" {
				titlePrefix = "Branch · "
			}
			remaining := 120 - len([]rune(titlePrefix))
			if remaining < 1 {
				return ErrInvalid
			}
			runes := []rune(source.Title)
			title = titlePrefix + string(runes[:min(110, remaining, len(runes))])
		}
		if len([]rune(title)) > 120 {
			return ErrInvalid
		}
		key := id.New("chat")
		var through int64
		project, err := readProject(ctx, tx.Client(), account, source.GroupID)
		if err != nil {
			return err
		}
		history, err := readHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		prefix := history.history
		var point *ent.Message
		question := isQuestionMessageID(messageID)
		if messageID != "" {
			if question {
				point, err = readQuestionMessage(ctx, tx.Client(), account, conversation, messageID)
			} else {
				point, err = tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID),
					message.RoleEQ("assistant"), message.AttachmentIsNil()).Only(ctx)
			}
			if err != nil {
				return err
			}
			prefix, through, err = branchHistory(ctx, tx, point, workspaceRoot(project), s.Blobs.Limits().QuoteChars)
			if err != nil {
				return err
			}
		}
		window, err := history.window.Cut(history.history, prefix)
		if err != nil {
			return err
		}
		history.history = prefix
		raw, err := json.Marshal(history.history)
		if err != nil {
			return err
		}
		out, err = createConversationRecord(ctx, tx, key, account, title, conv.KindOrdinary, source.GroupID,
			func(create *ent.ConversationCreate) {
				create.SetModelAlias(source.ModelAlias).SetReasoningEffort(source.ReasoningEffort).SetRuntimeMode(source.RuntimeMode).SetSeed(raw).SetBranchSourceID(source.ID).SetBranchSourceTitle(source.Title).SetMeta(slices.Clone(source.Meta))
			})
		if err != nil {
			return err
		}
		messageRefs := branchHistoryReferences(history.history)
		if err := s.copyBranchMessages(ctx, tx, out, conversation, through, messageRefs); err != nil {
			return err
		}
		if question {
			// Branches inherit visible messages, not the source turn's question wait.
			if err := tx.Message.Create().SetKey(branchMessageKey(key, point.Key)).SetConversationID(key).SetTurnID("").
				SetRole("assistant").SetBody(point.Body).SetCreatedAt(point.CreatedAt).Exec(ctx); err != nil {
				return err
			}
		}
		changed := rewriteBranchHistory(history.history, messageRefs)
		if changed {
			raw, err = json.Marshal(history.history)
			if err != nil {
				return err
			}
		}
		if changed {
			if err := tx.Conversation.UpdateOneID(key).SetSeed(raw).Exec(ctx); err != nil {
				return err
			}
		}
		if changed || window.Version != 0 {
			update := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(key)).SetHistory(raw)
			if window.Version != 0 {
				// Only local message references changed after Cut verified the prefix.
				window, err = window.Rebind(history.history)
				if err != nil {
					return err
				}
				body, err := window.Marshal()
				if err != nil {
					return err
				}
				update.SetPromptWindow(body)
			}
			if err := update.Exec(ctx); err != nil {
				return err
			}
		}
		out, err = updateBranchBoundary(ctx, tx, key)
		if err == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return err
	})
	return out, err
}

func branchHistory(ctx context.Context, tx *ent.Tx, point *ent.Message, root string, quoteChars int) ([]model.Message, int64, error) {
	conversation := point.ConversationID
	question := isQuestionMessageID(point.Key)
	boundary := tx.Message.Query().Where(message.ConversationIDEQ(conversation))
	if question {
		// Legacy synchronous calls could resume and produce a final reply in the same turn.
		boundary.Where(message.TurnIDEQ(point.TurnID), message.CreatedAtLTE(point.CreatedAt),
			message.Or(message.RoleNEQ("assistant"), message.AttachmentNotNil()))
	} else {
		boundary.Where(messageBatchRows(point.Key))
	}
	through, err := boundary.Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
	if err != nil {
		return nil, 0, err
	}
	prior, err := tx.Run.Query().Where(run.IDEQ(point.TurnID), run.ConversationIDEQ(conversation)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, 0, err
	}
	if prior != nil && len(prior.Checkpoint) > 0 {
		raw := prior.Checkpoint
		var state checkpoint
		if err := json.Unmarshal(raw, &state); err != nil {
			return nil, 0, err
		}
		if !question || state.Questions != nil && state.Questions.Display() == point.Body {
			state.recoverPending()
			if history := removeLegacyPrompt(state.History); len(history) > 0 {
				return history, through, nil
			}
		}
	}
	rows, err := branchMessages(tx.Client(), conversation, through).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	files, err := messageBatchFiles(ctx, tx.Client(), conversation, rows...)
	if err != nil {
		return nil, 0, err
	}
	if question {
		rows = append(rows, point)
	}
	var history []model.Message
	for _, row := range rows {
		if row.SendKey != "" || row.Role == "attachment" || row.Role == "assistant" && len(row.Attachment) != 0 {
			continue
		}
		body, err := historyMessageBody(ctx, tx.Client(), row, root)
		if err != nil {
			return nil, 0, err
		}
		header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
		value := visibleHistoryMessage(header, withHistoryQuote(body, row, quoteChars), files[row.Key], root)
		history = append(history, value)
	}
	return history, through, nil
}

func branchMessages(client *ent.Client, conversation string, through int64) *ent.MessageQuery {
	query := client.Message.Query().Where(message.ConversationIDEQ(conversation), withoutUndeliveredSubmission())
	if through != 0 {
		query.Where(message.IDLTE(through))
	}
	return query.Order(ent.Asc(message.FieldID))
}

func (s *Service) copyBranchMessages(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, source string, through int64, messageRefs map[string]string) error {
	if through == 0 {
		last, err := latestMessageSequence(ctx, tx.Client(), source)
		if err != nil {
			return err
		}
		through = last
	}
	changes, err := SentModelChanges(ctx, tx, source, 0, through)
	if err != nil {
		return err
	}
	var after int64
	copyChangesBefore := func(sequence int64) error {
		for len(changes) > 0 && (sequence == 0 || changes[0].AfterMessageSequence < sequence) {
			row := changes[0]
			changes = changes[1:]
			var change ModelChange
			if err := json.Unmarshal([]byte(row.Body), &change); err != nil {
				return err
			}
			change.Inherited = true
			if err := tx.Event.Create().SetConversationID(branch.ID).SetTurnID("").SetKind(ModelSelectionChanged).
				SetBody(promptJSON(change)).SetAfterMessageSequence(after).SetCreatedAt(row.CreatedAt).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	const pageSize = 100
	query := branchMessages(tx.Client(), source, through).Limit(pageSize)
	page := query.Clone()

	for {
		rows, err := page.All(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		if err := RestoreComposerContent(ctx, tx.Client(), rows); err != nil {
			return err
		}
		batch := make([]*ent.MessageCreate, 0, len(rows))
		for _, row := range rows {
			key := branchMessageKey(branch.ID, row.Key)
			if _, present := messageRefs[row.Key]; present {
				messageRefs[row.Key] = key
			}
			if previous, ok := strings.CutPrefix(row.Key, source+":"); ok {
				for {
					if ref, present := messageRefs[previous]; present && ref == "" {
						messageRefs[previous] = key
					}
					parent, tail, cut := strings.Cut(previous, ":")
					if !cut || !strings.HasPrefix(parent, "chat_") {
						break
					}
					previous = tail
				}
			}
			reply := VisibleReplyTo(row)
			if reply != "" {
				reply = branchMessageKey(branch.ID, reply)
			}
			if err := s.referenceBranchFiles(ctx, tx, branch, row); err != nil {
				return err
			}
			create := tx.Message.Create().SetKey(key).SetConversationID(branch.ID).SetTurnID("").
				SetRole(row.Role).SetBody(row.Body).SetComposerContent(row.ComposerContent).SetReplyTo(reply).SetQuestionQuote(row.QuestionQuote).SetQuestionReplies(row.QuestionReplies).
				SetAttachments(row.Attachments).SetKnowledgeReferences(row.KnowledgeReferences).SetKnowledgeContext(row.KnowledgeContext).SetCreatedAt(row.CreatedAt).SetPlanProposal(row.PlanProposal).
				SetSourceAgentID(row.SourceAgentID).SetSourceName(row.SourceName).
				SetChannelID(row.ChannelID).SetChannelLabel(row.ChannelLabel)
			if row.ModelSelection != nil {
				create.SetModelSelection(row.ModelSelection)
			}
			if row.ChannelSource != nil {
				create.SetChannelSource(row.ChannelSource)
			}
			if row.SendKey != "" {
				create.SetSendKey(branchMessageKey(branch.ID, row.SendKey))
			}
			if len(row.Attachment) != 0 {
				create.SetAttachment(row.Attachment)
			}
			batch = append(batch, create)
		}
		copied, err := tx.Message.CreateBulk(batch...).Save(ctx)
		if err != nil {
			return err
		}
		for i, row := range rows {
			if err := copyChangesBefore(row.ID); err != nil {
				return err
			}
			after = copied[i].ID
		}
		if len(rows) < pageSize {
			break
		}
		page = query.Clone().Where(message.IDGT(rows[len(rows)-1].ID))
	}
	return copyChangesBefore(0)
}

func branchHistoryReferences(history []model.Message) map[string]string {
	references := make(map[string]string)
	for _, entry := range history {
		if header, _, ok := modelInputHeader(entry); ok {
			references[header.id] = ""
		}
	}
	return references
}

func rewriteBranchHistory(history []model.Message, references map[string]string) bool {
	changed := false
	for _, entry := range history {
		header, body, ok := modelInputHeader(entry)
		if !ok || references[header.id] == "" {
			continue
		}
		header.id = references[header.id]
		text, _ := model.AsMessagePart[model.TextPart](entry.Content[0])
		text.Text = header.prepend(body)
		entry.Content[0] = text
		changed = true
	}
	return changed
}

func (s *Service) referenceBranchFiles(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, row *ent.Message) error {
	var files []MessageAttachment
	if len(row.Attachments) != 0 {
		if err := json.Unmarshal(row.Attachments, &files); err != nil {
			return err
		}
	}
	item, err := MessageFile(row)
	if err != nil {
		return err
	}
	if item != nil {
		files = append(files, *item)
	}
	if row.Role == "attachment" {
		var a attachment
		if json.Unmarshal([]byte(row.Body), &a) == nil {
			files = append(files, MessageAttachment{Path: a.Path})
		}
	}
	for _, f := range files {
		if id := blob.ChatFileID(f.Path); id != "" {
			if err := s.Blobs.InheritChatFile(ctx, tx, branch.ID, row.ConversationID, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func withoutUndeliveredSubmission() predicate.Message {
	return func(selector *entsql.Selector) {
		item := entsql.Table(submission.Table)
		invisible := entsql.Dialect(selector.Dialect()).Select(item.C(submission.FieldID)).From(item).
			Where(entsql.And(entsql.Or(entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(message.FieldKey)),
				entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(message.FieldSendKey))),
				entsql.NEQ(item.C(submission.FieldStatus), submission.StatusDelivered)))
		selector.Where(entsql.NotExists(invisible))
	}
}

func historyMessageBody(ctx context.Context, client *ent.Client, value *ent.Message, root string) (string, error) {
	if value.ComposerContent != nil {
		body := value.Body
		if root != "" {
			body = value.ComposerContent.Text()
		}
		return withComposerReferences(body, value.ComposerContent), nil
	}
	if root == "" {
		return value.Body, nil
	}
	item, err := client.Submission.Query().Where(submission.KeyEQ(value.Key)).Only(ctx)
	if ent.IsNotFound(err) {
		return value.Body, nil
	}
	if err != nil {
		return "", err
	}
	if string(item.Skills) != "[]" {
		return item.Draft, nil
	}
	return value.Body, nil
}

func latestMessageSequence(ctx context.Context, client *ent.Client, conversation string) (int64, error) {
	sequence, err := client.Message.Query().Where(message.ConversationIDEQ(conversation)).
		Order(ent.Desc(message.FieldID)).FirstID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	return sequence, err
}

func updateBranchBoundary(ctx context.Context, tx *ent.Tx, conversation string) (*ent.Conversation, error) {
	sequence, err := latestMessageSequence(ctx, tx.Client(), conversation)
	if err != nil {
		return nil, err
	}
	return tx.Conversation.UpdateOneID(conversation).SetBranchAfterMessageSequence(sequence).Save(ctx)
}
