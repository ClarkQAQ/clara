package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	conv "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/pkg/model"
	"clara/pkg/tool"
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
		if !enabled {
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
			entstore.MarkChangeAfterCommit(ctx, tx)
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
		var history historySource
		project, err := readProject(ctx, tx.Client(), account, source.GroupID)
		if err != nil {
			return err
		}
		if messageID == "" {
			history, err = readHistory(ctx, tx, conversation)
		} else {
			history.history, through, err = branchHistory(ctx, tx, conversation, messageID, workspaceRoot(project))
			if err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		raw, err := json.Marshal(history.history)
		if err != nil {
			return err
		}
		out, err = createConversationRecord(ctx, tx, key, account, title, conv.KindOrdinary, source.GroupID,
			func(create *ent.ConversationCreate) {
				create.SetSeed(raw).SetBranchSourceID(source.ID).SetBranchSourceTitle(source.Title).SetMeta(slices.Clone(source.Meta))
			})
		if err != nil {
			return err
		}
		messageRefs := branchHistoryReferences(history.history)
		refs, err := s.copyBranchMessages(ctx, tx, out, conversation, through, messageRefs)
		if err != nil {
			return err
		}
		changed := rewriteBranchHistory(history.history, messageRefs)
		if changed {
			raw, err = json.Marshal(history.history)
			if err != nil {
				return err
			}
		}
		if rewritten := rewriteAttachmentJSON(raw, refs); rewritten != nil {
			raw, changed = rewritten, true
		}
		if changed {
			if err := tx.Conversation.UpdateOneID(key).SetSeed(raw).Exec(ctx); err != nil {
				return err
			}
			if err := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(key)).SetHistory(raw).Exec(ctx); err != nil {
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

func branchHistory(ctx context.Context, tx *ent.Tx, conversation, messageID, root string) ([]model.Message, int64, error) {
	point, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.KeyEQ(messageID),
		message.RoleEQ("assistant"), message.AttachmentIsNil()).Only(ctx)
	if err != nil {
		return nil, 0, err
	}
	through, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), messageBatchRows(point.Key)).
		Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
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
		state.recoverPending()
		if history := removeLegacyPrompt(state.History); len(history) > 0 {
			return history, through, nil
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
		value := visibleHistoryMessage(header, withHistoryQuote(body, row), files[row.Key], root)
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

func (s *Service) copyBranchMessages(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, source string, through int64, messageRefs map[string]string) (map[string]string, error) {
	const pageSize = 100
	query := branchMessages(tx.Client(), source, through).Limit(pageSize)
	page := query.Clone()
	refs := make(map[string]string)
	for {
		rows, err := page.All(ctx)
		if err != nil || len(rows) == 0 {
			return refs, err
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
			reply := row.ReplyTo
			if reply != "" {
				reply = branchMessageKey(branch.ID, reply)
			}
			body, files, file, err := s.copyBranchFiles(ctx, tx, branch, row, refs)
			if err != nil {
				return nil, err
			}
			create := tx.Message.Create().SetKey(key).SetConversationID(branch.ID).SetTurnID("").
				SetRole(row.Role).SetBody(body).SetReplyTo(reply).SetQuestionQuote(row.QuestionQuote).
				SetAttachments(files).SetKnowledgeReferences(row.KnowledgeReferences).SetKnowledgeContext(row.KnowledgeContext).SetCreatedAt(row.CreatedAt).SetPlanProposal(row.PlanProposal).
				SetSourceAgentID(row.SourceAgentID).SetSourceName(row.SourceName).
				SetChannelID(row.ChannelID).SetChannelLabel(row.ChannelLabel)
			if row.ChannelSource != nil {
				create.SetChannelSource(row.ChannelSource)
			}
			if row.SendKey != "" {
				create.SetSendKey(branchMessageKey(branch.ID, row.SendKey))
			}
			if len(file) != 0 {
				create.SetAttachment(file)
			}
			batch = append(batch, create)
		}
		if err := tx.Message.CreateBulk(batch...).Exec(ctx); err != nil || len(rows) < pageSize {
			return refs, err
		}
		page = query.Clone().Where(message.IDGT(rows[len(rows)-1].ID))
	}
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

func (s *Service) copyBranchFiles(ctx context.Context, tx *ent.Tx, branch *ent.Conversation, row *ent.Message, refs map[string]string) (string, []byte, []byte, error) {
	copyFile := func(name, label string) error {
		if !blob.IsConversationFilePath(name) || refs[name] != "" {
			return nil
		}
		target := conversationAttachmentPath(branch.ID+":"+name, 0, label)
		err := s.Blobs.BackfillConversationFile(ctx, tx, branch.AccountID, branch.ID, branch.Title, name, target,
			blob.ConversationFiles, time.UnixMilli(row.CreatedAt), blob.ConversationBranchAttachmentKey)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			refs[name] = target
			refs[localURI(name)] = localURI(target)
		}
		return err
	}
	file, err := MessageFile(row)
	if err != nil {
		return "", nil, nil, err
	}
	if file != nil {
		if err := copyFile(file.Path, file.Name); err != nil {
			return "", nil, nil, err
		}
		data := row.Attachment
		if rewritten := rewriteAttachmentJSON(data, refs); rewritten != nil {
			data = rewritten
		}
		return row.Body, row.Attachments, data, nil
	}
	body, attachments := row.Body, row.Attachments
	if row.Role == "attachment" {
		var item attachment
		if json.Unmarshal([]byte(body), &item) == nil && item.Name != "" {
			if err := copyFile(item.Path, item.Name); err != nil {
				return "", nil, nil, err
			}
			if raw := rewriteAttachmentJSON([]byte(body), refs); raw != nil {
				body = string(raw)
			}
		}
	}
	var files []MessageAttachment
	if json.Unmarshal(attachments, &files) == nil {
		for _, file := range files {
			if err := copyFile(file.Path, file.Name); err != nil {
				return "", nil, nil, err
			}
		}
		if raw := rewriteAttachmentJSON(attachments, refs); raw != nil {
			attachments = raw
		}
	}
	return body, attachments, nil, nil
}

func localURI(name string) string {
	return (agentfs.Target{Scheme: "local", Path: name}).String()
}

// rewriteAttachmentJSON changes structured paths and the attachment lines we
// added to saved model input. It leaves user and assistant chat messages intact.
func rewriteAttachmentJSON(raw []byte, refs map[string]string) []byte {
	if len(raw) == 0 || len(refs) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || !rewriteAttachmentValue(value, refs) {
		return nil
	}
	encoded, _ := json.Marshal(value)
	return encoded
}

func rewriteAttachmentValue(value any, refs map[string]string) bool {
	changed := false
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			changed = rewriteAttachmentValue(item, refs) || changed
		}
	case map[string]any:
		for key, item := range value {
			if text, ok := item.(string); ok {
				switch key {
				case "path", "from", "to", "cwd", "workdir", "text", "detail":
					if replacement := refs[text]; replacement != "" {
						value[key] = replacement
						changed = true
					} else if key == "text" {
						lines := strings.Split(text, "\n")
						for index, line := range lines {
							name, attachment := strings.CutPrefix(line, "Attachment: ")
							if replacement := refs[name]; attachment && replacement != "" {
								lines[index] = "Attachment: " + replacement
								value[key] = strings.Join(lines, "\n")
								changed = true
							}
						}
					}
				case "input":
					if replacement := rewriteAttachmentJSON([]byte(text), refs); replacement != nil {
						value[key] = string(replacement)
						changed = true
					}
				}
			} else {
				changed = rewriteAttachmentValue(item, refs) || changed
			}
		}
	}
	return changed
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
