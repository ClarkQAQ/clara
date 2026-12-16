package agent

import (
	"context"
	"encoding/json"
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
	rows, err := tx.Message.Query().Where(message.ConversationIDEQ(id), conversationalMessage(),
		withoutUndeliveredSubmission()).Order(message.ByID(entsql.OrderDesc())).Limit(200).All(ctx)
	if err != nil {
		return err
	}
	files, err := messageBatchFiles(ctx, tx.Client(), id, rows...)
	if err != nil {
		return err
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
			return err
		}
		for _, input := range inputs {
			var skills []json.RawMessage
			if err := json.Unmarshal(input.Skills, &skills); err != nil {
				return err
			}
			if len(skills) != 0 {
				drafts[input.Key] = input.Draft
			}
		}
	}
	history := make([]model.Message, 0, len(rows))
	bytes := 0
	for _, row := range rows {
		body := row.Body
		if draft, exists := drafts[row.Key]; exists {
			body = draft
		} else if root != "" && row.ComposerContent != nil {
			body = row.ComposerContent.Text()
		}
		body = withConversationReferences(body, row.ComposerContent)
		body = withHistoryQuote(body, row)
		bytes += len(body) + messageFilesSize(files[row.Key])
		if bytes > 1<<20 && len(history) > 0 {
			break
		}
		header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
		value := visibleHistoryMessage(header, body, files[row.Key], root)
		history = append(history, value)
	}
	slices.Reverse(history)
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
	return "Replying to the following message:\n" + limitedReplyQuote(quote) + "\n\n" + body
}

func limitedReplyQuote(quote string) string {
	const maxRunes = 1000
	if len(quote) <= maxRunes {
		return quote
	}
	chars := []rune(quote)
	return string(chars[:min(maxRunes, len(chars))])
}

func withHistoryQuote(body string, row *ent.Message) string {
	if row.QuestionQuote != "" {
		return withQuestionQuote(body, row.QuestionQuote)
	}
	if row.ChannelSource != nil {
		return withReplyQuote(body, row.ChannelSource.QuotedText)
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
