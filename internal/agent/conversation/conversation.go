package conversation

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/agent/checkpoint"
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	turnstate "clara/internal/agent/turn"
	"clara/internal/agent/workspace"
	"clara/internal/blob"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/util/id"
	entsql "entgo.io/ent/dialect/sql"
)

func (s *Service) SetPlanMode(ctx context.Context, account, conversation string, enabled bool) error {
	var stopping turnstate.Job
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		item, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if item.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if item.Archived {
			return host.ErrArchived
		}
		if item.PlanMode && !enabled {
			active, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), run.PlanIDNEQ(""), runevents.ActiveRunState()).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if active != nil {
				j := turnstate.Job{
					Identity: turnstate.Identity{Turn: active.ID, Conversation: conversation, Account: account, Kind: string(item.Kind), PlanID: active.PlanID},
				}
				if active.State == run.StateQueued {
					if err := s.stopQueuedTurn(ctx, tx, j); err != nil {
						return err
					}
				} else {
					if err := s.BeginTurnStop(ctx, tx, j, active.State); err != nil {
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
		return runevents.InsertEvent(ctx, s.DB, tx, conversation, "", "mode", "")
	})
	if err == nil && stopping.Turn != "" {
		s.Scheduler.CancelStoppingTurn(stopping.Identity)
	}
	return err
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
		source, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if source.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if source.Temporary {
			return ErrTemporaryConversation
		}
		if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		title = strings.TrimSpace(title)
		if title == "" {
			if strings.TrimSpace(titlePrefix) == "" {
				titlePrefix = "Branch · "
			}
			remaining := 120 - len([]rune(titlePrefix))
			if remaining < 1 {
				return host.ErrInvalid
			}
			runes := []rune(source.Title)
			title = titlePrefix + string(runes[:min(110, remaining, len(runes))])
		}
		if len([]rune(title)) > 120 {
			return host.ErrInvalid
		}
		key := id.New("chat")
		var through int64
		project, err := turnstate.ReadProject(ctx, tx.Client(), account, source.GroupID)
		if err != nil {
			return err
		}
		history, err := chatlog.ReadHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		prefix := history.History
		var point *ent.Message
		question := IsQuestionMessageID(messageID)
		if messageID != "" {
			if question {
				point, err = ReadQuestionMessage(ctx, tx.Client(), account, conversation, messageID)
			} else {
				point, err = tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID),
					message.RoleEQ("assistant"), message.AttachmentIsNil()).Only(ctx)
			}
			if err != nil {
				return err
			}
			prefix, through, err = branchHistory(ctx, tx, point, turnstate.WorkspaceRoot(project), s.Blobs.Limits().QuoteChars)
			if err != nil {
				return err
			}
		}
		window, err := history.Window.Cut(history.History, prefix)
		if err != nil {
			return err
		}
		history.History = prefix
		raw, err := json.Marshal(history.History)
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
		messageRefs := branchHistoryReferences(history.History)
		if err := s.copyBranchMessages(ctx, tx, out, conversation, through, messageRefs); err != nil {
			return err
		}
		if question {
			// Branches inherit visible messages, not the source turn's question wait.
			if err := tx.Message.Create().SetKey(chatlog.BranchMessageKey(key, point.Key)).SetConversationID(key).SetTurnID("").
				SetDisplayGroupID(chatlog.BranchDisplayGroup(key, point)).
				SetRole("assistant").SetBody(point.Body).SetCreatedAt(point.CreatedAt).Exec(ctx); err != nil {
				return err
			}
		}
		changed := rewriteBranchHistory(history.History, messageRefs)
		if changed {
			raw, err = json.Marshal(history.History)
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
				window, err = window.Rebind(history.History)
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
	question := IsQuestionMessageID(point.Key)
	boundary := tx.Message.Query().Where(message.ConversationIDEQ(conversation))
	if question {
		// Legacy synchronous calls could resume and produce a final reply in the same turn.
		boundary.Where(message.TurnIDEQ(point.TurnID), message.CreatedAtLTE(point.CreatedAt),
			message.Or(message.RoleNEQ("assistant"), message.AttachmentNotNil()))
	} else {
		boundary.Where(chatlog.MessageBatchRows(point.Key))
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
		var state checkpoint.State
		if err := json.Unmarshal(raw, &state); err != nil {
			return nil, 0, err
		}
		if !question || state.Questions != nil && state.Questions.Display() == point.Body {
			state.RecoverPending()
			if history := chatlog.RemoveLegacyPrompt(state.History); len(history) > 0 {
				return history, through, nil
			}
		}
	}
	rows, err := branchMessages(tx.Client(), conversation, through).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	files, err := chatlog.MessageBatchFiles(ctx, tx.Client(), conversation, rows...)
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
		body, err := HistoryMessageBody(ctx, tx.Client(), row, root)
		if err != nil {
			return nil, 0, err
		}
		header := chatlog.MessageHeader{ID: row.Key, Event: row.Role, Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, CreatedAt: row.CreatedAt, Source: row.ChannelSource}
		value := workspace.VisibleHistoryMessage(header, workspace.WithHistoryQuote(body, row, quoteChars), files[row.Key], root)
		history = append(history, value)
	}
	return history, through, nil
}

func branchMessages(client *ent.Client, conversation string, through int64) *ent.MessageQuery {
	query := client.Message.Query().Where(message.ConversationIDEQ(conversation), store.WithoutUndeliveredSubmission())
	if through != 0 {
		query.Where(message.IDLTE(through))
	}
	return query.Order(ent.Asc(message.FieldID))
}

func (s *Service) copyBranchMessages(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, source string, through int64, messageRefs map[string]string) error {
	if through == 0 {
		last, err := chatlog.LatestMessageSequence(ctx, tx.Client(), source)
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
				SetBody(host.PromptJSON(change)).SetAfterMessageSequence(after).SetCreatedAt(row.CreatedAt).Exec(ctx); err != nil {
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
		if err := chatlog.RestoreComposerContent(ctx, tx.Client(), rows); err != nil {
			return err
		}
		if err := chatlog.RestoreInputGroups(ctx, tx, source, rows); err != nil {
			return err
		}
		batch := make([]*ent.MessageCreate, 0, len(rows))
		for _, row := range rows {
			key := chatlog.BranchMessageKey(branch.ID, row.Key)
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
			reply := chatlog.VisibleReplyTo(row)
			if reply != "" {
				reply = chatlog.BranchMessageKey(branch.ID, reply)
			}
			if err := s.referenceBranchFiles(ctx, tx, branch, row); err != nil {
				return err
			}
			create := tx.Message.Create().SetKey(key).SetConversationID(branch.ID).SetTurnID("").
				SetDisplayGroupID(chatlog.BranchDisplayGroup(branch.ID, row)).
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
				create.SetSendKey(chatlog.BranchMessageKey(branch.ID, row.SendKey))
			}
			if len(row.Attachment) != 0 {
				create.SetAttachment(row.Attachment)
				if row.Role == "assistant" {
					create.SetAttachmentLinkID(cmp.Or(row.AttachmentLinkID, row.Key))
				}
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
		if header, _, ok := chatlog.ModelInputHeader(entry); ok {
			references[header.ID] = ""
		}
	}
	return references
}

func rewriteBranchHistory(history []model.Message, references map[string]string) bool {
	changed := false
	for _, entry := range history {
		header, body, ok := chatlog.ModelInputHeader(entry)
		if !ok || references[header.ID] == "" {
			continue
		}
		header.ID = references[header.ID]
		text, _ := model.AsMessagePart[model.TextPart](entry.Content[0])
		text.Text = header.Prepend(body)
		entry.Content[0] = text
		changed = true
	}
	return changed
}

func (s *Service) referenceBranchFiles(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, row *ent.Message) error {
	var files []chatlog.MessageAttachment
	if len(row.Attachments) != 0 {
		if err := json.Unmarshal(row.Attachments, &files); err != nil {
			return err
		}
	}
	item, err := chatlog.MessageFile(row)
	if err != nil {
		return err
	}
	if item != nil {
		files = append(files, *item)
	}
	if row.Role == "attachment" {
		var a chatlog.Attachment
		if json.Unmarshal([]byte(row.Body), &a) == nil {
			files = append(files, chatlog.MessageAttachment{Path: a.Path})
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

func HistoryMessageBody(ctx context.Context, client *ent.Client, value *ent.Message, root string) (string, error) {
	if value.ComposerContent != nil {
		body := value.Body
		if root != "" {
			body = value.ComposerContent.Text()
		}
		return chatlog.WithComposerReferences(body, value.ComposerContent), nil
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

func updateBranchBoundary(ctx context.Context, tx *ent.Tx, conversation string) (*ent.Conversation, error) {
	sequence, err := chatlog.LatestMessageSequence(ctx, tx.Client(), conversation)
	if err != nil {
		return nil, err
	}
	return tx.Conversation.UpdateOneID(conversation).SetBranchAfterMessageSequence(sequence).Save(ctx)
}
