package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/agentcontextrunusage"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/sidebargroup"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func requireSharedMemory(ctx context.Context, client *ent.Client, account, id string) error {
	_, err := client.Conversation.Query().Where(
		conversation.AccountIDEQ(account), conversation.IDEQ(id), conversation.TemporaryEQ(false),
	).OnlyID(ctx)
	return err
}

type projectWorkspace struct {
	*ent.SidebarGroup
	root string
}

func readProject(ctx context.Context, client *ent.Client, account, project string) (*projectWorkspace, error) {
	if project == "" {
		return &projectWorkspace{SidebarGroup: &ent.SidebarGroup{}}, nil
	}
	group, err := client.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account), sidebargroup.IDEQ(project)).Only(ctx)
	if err != nil {
		return nil, err
	}
	root, err := blob.ProjectFolder(ctx, client, account, group.WorkspaceFolderID)
	if err != nil {
		return nil, err
	}
	return &projectWorkspace{SidebarGroup: group, root: root}, nil
}

func workspaceRoot(project *projectWorkspace) string {
	if project != nil {
		return project.root
	}
	return ""
}

func (j job) personalizationAllowed() bool {
	return !j.temporary || j.temporaryPersonalization == nil || *j.temporaryPersonalization
}

func (j job) importantMemoryAllowed() bool {
	return !j.temporary || (j.temporaryPersonalization != nil && *j.temporaryPersonalization)
}

func (j job) workspaceOptions() agentfs.WorkspaceOptions {
	options := agentfs.WorkspaceOptions{HideMemory: j.temporary, HideAccountInstructions: !j.personalizationAllowed(),
		ResidentInstructions: j.kind == "clara", ShowHomeGreetings: j.kind == "clara"}
	if j.project != nil {
		options.ProjectID = j.project.ID
	}
	return options
}

func (s *Service) RebaseProjectContext(ctx context.Context, tx *ent.Tx, id string, project *ent.SidebarGroup) error {
	chat, err := s.DB.LockConversation(ctx, tx, id)
	if err != nil {
		return err
	}
	working, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(id)).Only(ctx)
	if err != nil {
		return err
	}
	var root string
	if project.ID != "" {
		root, err = blob.ProjectFolder(ctx, tx.Client(), project.AccountID, project.WorkspaceFolderID)
		if err != nil {
			return err
		}
	}
	query := tx.Message.Query().Where(message.ConversationIDEQ(id), conversationalMessage(), withoutUndeliveredSubmission())
	history, err := s.rebuildHistory(ctx, tx, query, id, root)
	if err != nil {
		return err
	}
	if err := replaceAgentHistory(ctx, tx, id, working.Version, history); err != nil {
		return err
	}
	if err := resetProjectContextFloor(ctx, tx, chat); err != nil {
		return err
	}
	if err := tx.Run.Update().Where(run.ConversationIDEQ(id), run.KindEQ(run.KindOrdinary),
		run.CheckpointNotNil()).ClearCheckpoint().Exec(ctx); err != nil {
		return err
	}
	_, err = s.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: id, Kind: "plan", Body: "{}", CreatedAt: now(),
	})
	return err
}

func (s *Service) rebuildHistory(ctx context.Context, tx *ent.Tx, query *ent.MessageQuery, id, root string) ([]model.Message, error) {
	const batch = 200
	limits := s.Blobs.Limits()
	var history []model.Message
	var before int64
	bytes := 0
batches:
	for {
		page := query.Clone().Order(message.ByID(entsql.OrderDesc())).Limit(batch)
		if before > 0 {
			page.Where(message.IDLT(before))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return nil, err
		}
		files, err := messageBatchFiles(ctx, tx.Client(), id, rows...)
		if err != nil {
			return nil, err
		}
		drafts := make(map[string]string)
		if root != "" && len(rows) > 0 {
			keys := make([]string, 0, len(rows))
			for _, row := range rows {
				keys = append(keys, row.Key)
			}
			inputs, err := tx.Submission.Query().Where(submission.KeyIn(keys...)).
				Select(submission.FieldKey, submission.FieldDraft, submission.FieldSkills).All(ctx)
			if err != nil {
				return nil, err
			}
			for _, input := range inputs {
				var skills []json.RawMessage
				if err := json.Unmarshal(input.Skills, &skills); err != nil {
					return nil, err
				}
				if len(skills) != 0 {
					drafts[input.Key] = input.Draft
				}
			}
		}
		for _, row := range rows {
			body := row.Body
			if draft, exists := drafts[row.Key]; exists {
				body = draft
			} else if root != "" && row.ComposerContent != nil {
				body = row.ComposerContent.Text()
			}
			body = withComposerReferences(body, row.ComposerContent)
			body = withHistoryQuote(body, row, limits.QuoteChars)
			bytes += len(body) + messageFilesSize(files[row.Key])
			if bytes > limits.HistoryBytes && len(history) > 0 {
				history = append(history, model.NewUserMessage(fmt.Sprintf("[Earlier history omitted. Use message_search with before_seq=%d to read earlier messages.]", before)))
				break batches
			}
			header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
			value := visibleHistoryMessage(header, body, files[row.Key], root)
			history = append(history, value)
			before = row.ID
		}
		if len(rows) < batch {
			break
		}
	}
	slices.Reverse(history)
	return history, nil
}

func resetProjectContextFloor(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	latest, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID)).
		Order(run.BySequence(entsql.OrderDesc())).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	floor := chat.ContextFloor
	if latest != nil {
		floor = max(floor, latest.Sequence)
	}
	if err := tx.Conversation.UpdateOneID(chat.ID).ClearSeed().SetContextFloor(floor).Exec(ctx); err != nil {
		return err
	}
	if floor > chat.ContextFloor {
		_, err := tx.AgentContextRunUsage.Delete().Where(agentcontextrunusage.ConversationIDEQ(chat.ID)).Exec(ctx)
		return err
	}
	return nil
}

func visibleHistoryMessage(header messageHeader, body string, attachments []MessageAttachment, root string) model.Message {
	if header.event == "assistant" {
		return model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: body}}}
	}
	text := withAttachments(body, attachments, root)
	return model.NewUserMessage(header.forConversation().prepend(text))
}

func withQuestionQuote(body, quote string) string {
	if quote == "" {
		return body
	}
	return "Answering the following question(s):\n" + quote + "\n\n" + body
}

func withReplyQuote(body, quote string) string {
	if quote == "" {
		return body
	}
	return "Replying to the following message:\n" + quote + "\n\n" + body
}

func limitedReplyQuote(quote, ref string, channel bool, maxRunes int) string {
	count := 0
	for index := range quote {
		if count == maxRunes {
			offset := "offset"
			if channel {
				offset = "quote_offset"
			}
			return quote[:index] + fmt.Sprintf("\n[Quote continues. Use message_search with message_id=%q and %s=%d.]", ref, offset, count)
		}
		count++
	}
	return quote
}

func withHistoryQuote(body string, row *ent.Message, maxRunes int) string {
	if row.QuestionQuote != "" {
		return withQuestionQuote(body, row.QuestionQuote)
	}
	if row.ChannelSource != nil {
		return withReplyQuote(body, limitedReplyQuote(row.ChannelSource.QuotedText, messageReference(row), true, maxRunes))
	}
	return body
}

func visibleAttachments(files []MessageAttachment, root string) []MessageAttachment {
	if root == "" {
		return files
	}
	visible := make([]MessageAttachment, 0, len(files))
	for _, file := range files {
		if blob.IsConversationFilePath(file.Path) {
			visible = append(visible, file)
			continue
		}
		if name, allowed := agentfs.WorkspaceName(root, file.Path); allowed {
			file.Path = name
			visible = append(visible, file)
		}
	}
	return visible
}
