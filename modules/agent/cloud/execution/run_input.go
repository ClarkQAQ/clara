package execution

import (
	"context"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/workspace"
	"clara/pkg/model"
)

func (s *Service) Receive(ctx context.Context, j turnstate.Job, state *checkpoint.State) ([]model.Message, error) {
	root := turnstate.WorkspaceRoot(j.Project)
	var rows []chatlog.PendingRunInput
	var staged []string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		rows, err = PendingRunInputs(ctx, tx.Client(), j, root)
		if err != nil {
			return err
		}
		staged, err = tx.Submission.Query().Where(chats.QueuedSubmissions(j.Conversation)...).Where(submission.TurnIDEQ(j.Turn)).
			Order(ent.Asc(submission.FieldID)).Select(submission.FieldKey).Strings(ctx)
		return err
	})
	if err != nil || len(rows)+len(staged) == 0 {
		return nil, err
	}
	memory, err := s.Prompting.ReadMemoryChange(ctx, j, state)
	if err != nil {
		return nil, err
	}
	snapshot, zone, err := s.Prompting.CaptureInputContext(ctx, j, j.Cwd, len(state.History), true)
	if err != nil {
		return nil, err
	}
	var input []model.Message
	var next checkpoint.State
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		chat, err := s.DB.LockConversation(ctx, tx, j.Conversation)
		if err != nil {
			return err
		}
		delivered, err := chatlog.HasDeliveredInput(ctx, tx, j)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(rows)+len(staged))
		for _, row := range rows {
			seen[row.ID] = true
		}
		if len(staged) > 0 {
			items, err := tx.Submission.Query().Where(chats.QueuedSubmissions(j.Conversation)...).Where(submission.TurnIDEQ(j.Turn), submission.KeyIn(staged...)).
				Order(ent.Asc(submission.FieldID)).All(ctx)
			if err != nil {
				return err
			}
			for _, item := range items {
				key := ""
				if delivered {
					key = chats.SteeringMessageKey(chat, j.Turn, item.Key)
				}
				if err := s.Conversations.CommitSubmission(ctx, tx, chat, item, j.Turn, key); err != nil {
					return err
				}
				seen[item.Key] = true
			}
			if len(items) > 0 {
				if err := runevents.QueueChanged(ctx, s.DB, tx, j.Conversation); err != nil {
					return err
				}
			}
		}
		pending, err := PendingRunInputs(ctx, tx.Client(), j, root)
		if err != nil {
			return err
		}
		// Only deliver inputs already present when the memory was read. A later
		// receive will snapshot memory before delivering any newer input.
		var consumed []chatlog.PendingRunInput
		quoteChars := s.Blobs.Limits().QuoteChars
		for _, row := range pending {
			if !seen[row.ID] {
				continue
			}
			body := row.Body
			if row.Role == "delegation" && j.Kind == "clara" {
				body, err = s.Messages.DelegationInput(ctx, tx, row)
				if err != nil {
					return err
				}
			}
			if row.Role == "clara" && j.Kind == "ordinary" {
				body, err = s.Conversations.AssignmentInput(ctx, tx, j, row)
				if err != nil {
					return err
				}
			}
			quote := workspace.LimitedReplyQuote(row.QuotedBody, row.QuoteRef, row.ChannelQuote, quoteChars)
			if len(row.QuestionReplies) > 0 {
				body = row.QuestionReplies.ModelText()
			} else if row.RevisedRequest {
				body = withRevisedRequest(workspace.WithQuestionQuote(body, row.QuestionQuote), quote)
			} else if row.QuestionQuote != "" {
				body = workspace.WithQuestionQuote(body, row.QuestionQuote)
			} else if row.QuotedBody != "" {
				body = workspace.WithReplyQuote(body, quote)
			}
			manifest, err := s.Activity.AttachmentDetails(ctx, tx, j.Conversation, "Attachment paths", chatlog.WithAttachments("", row.Attachments, root))
			if err != nil {
				return err
			}
			body += manifest
			header := chatlog.MessageHeader{ID: row.ID, Event: row.Role, Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, CreatedAt: row.CreatedAt, Source: row.ChannelSource}
			if j.Kind == "ordinary" {
				header = header.ForConversation()
			} else if row.Role == automations.AutomationInbox {
				// Previously queued notices stored the ID after the notification text.
				header.ID = ""
				header.InboxMessageID = strings.TrimPrefix(row.Body, "New inbox message: ")
				body = messaging.InboxNotice
			}
			message := model.NewUserMessage(header.PrependAt(body, zone))
			message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.Turn}
			if len(row.QuestionReplies) > 0 {
				message.Metadata.QuestionID = row.QuestionReplies[0].QuestionItemID
			}
			if row.Role == "clara" && j.Kind == "ordinary" {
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
		next.AppendPendingInputs(input...)
		for _, row := range consumed {
			if err := s.deliverRunInput(ctx, tx, j, row); err != nil {
				return err
			}
		}
		return checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, &next)
	})
	if err != nil {
		return nil, err
	}
	if len(input) > 0 {
		*state = next
	}
	return input, nil
}

func withRevisedRequest(body, original string) string {
	prompt := "The user revised the earlier request. Follow the revised request where the two differ. Keep earlier work that still applies. Do not repeat completed operations or operations with unknown outcomes just because of this revision."
	if original != "" {
		prompt += "\n\nEarlier request for reference:\n" + original
	}
	return prompt + "\n\nRevised request:\n" + body
}

func PendingRunInputs(ctx context.Context, client *ent.Client, j turnstate.Job, root string) ([]chatlog.PendingRunInput, error) {
	var inputs []chatlog.PendingRunInput
	if j.Kind == "clara" {
		events, err := client.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(false)).Order(ent.Asc(residentevent.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		var sources []*ent.Message
		for _, event := range events {
			row := chatlog.PendingRunInput{ID: event.Key, Role: event.Kind, Body: event.Body,
				ChannelID: "internal", CreatedAt: event.CreatedAt, ResidentEventID: event.ID}
			if event.MessageID != "" {
				source, err := chatlog.ReplyMessage(ctx, client, j.Conversation, event.MessageID)
				if err != nil && !ent.IsNotFound(err) {
					return nil, err
				}
				if source != nil {
					row.MessageID, row.ReplyTo = source.ID, source.ReplyTo
					row.Body = chatlog.WithComposerReferences(source.Body, source.ComposerContent)
					row.MessageKey = source.Key
					row.QuoteRef = chatlog.MessageReference(source)
					row.ChannelID, row.ChannelLabel, row.ChannelSource = source.ChannelID, source.ChannelLabel, source.ChannelSource
					row.CreatedAt, row.QuestionQuote, row.QuestionReplies = source.CreatedAt, source.QuestionQuote, source.QuestionReplies
					sources = append(sources, source)
				}
			}
			inputs = append(inputs, row)
		}
		files, err := chatlog.MessageBatchFiles(ctx, client, j.Conversation, sources...)
		if err != nil {
			return nil, err
		}
		for index := range inputs {
			inputs[index].Attachments = files[inputs[index].MessageKey]
		}
	} else {
		messages, err := client.Message.Query().Where(message.HasTurnInputsWith(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(false))).
			Order(ent.Asc(message.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		files, err := chatlog.MessageBatchFiles(ctx, client, j.Conversation, messages...)
		if err != nil {
			return nil, err
		}
		revised := make(map[string]bool)
		if len(messages) != 0 {
			keys := make([]string, 0, len(messages))
			for _, source := range messages {
				keys = append(keys, source.Key)
			}
			edits, err := client.Submission.Query().Where(submission.ConversationIDEQ(j.Conversation),
				submission.KeyIn(keys...), submission.EditSourceTurnIDNEQ("")).Select(submission.FieldKey).Strings(ctx)
			if err != nil {
				return nil, err
			}
			for _, key := range edits {
				revised[key] = true
			}
		}
		for _, source := range messages {
			body, err := chats.HistoryMessageBody(ctx, client, source, root)
			if err != nil {
				return nil, err
			}
			inputs = append(inputs, chatlog.PendingRunInput{ID: source.Key, Role: source.Role, Body: body, ReplyTo: source.ReplyTo,
				Attachments: files[source.Key], ChannelID: source.ChannelID, ChannelLabel: source.ChannelLabel,
				ChannelSource: source.ChannelSource, QuestionQuote: source.QuestionQuote, QuestionReplies: source.QuestionReplies,
				CreatedAt: source.CreatedAt, MessageID: source.ID, MessageKey: source.Key, QuoteRef: chatlog.MessageReference(source), RevisedRequest: revised[source.Key]})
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
		if chatlog.IsApprovalMessage(j.Conversation, inputs[i].ID, inputs[i].ReplyTo) {
			command, err := chats.ApprovalInput(ctx, client, j, inputs[i].ReplyTo)
			if err != nil {
				return nil, err
			}
			inputs[i].Body = command
			continue
		}
		quoted, err := chatlog.ReplyMessage(ctx, client, j.Conversation, inputs[i].ReplyTo)
		if err == nil {
			inputs[i].QuoteRef = chatlog.MessageReference(quoted)
			inputs[i].ChannelQuote = false
			inputs[i].QuotedBody, err = chatlog.ReplyMessageText(quoted)
			if err != nil {
				return nil, err
			}
		} else if !ent.IsNotFound(err) {
			return nil, err
		}
	}
	return inputs, nil
}

func (s *Service) deliverRunInput(ctx context.Context, tx *ent.Tx, j turnstate.Job, row chatlog.PendingRunInput) error {
	if row.ResidentEventID != 0 {
		if err := tx.ResidentEvent.UpdateOneID(row.ResidentEventID).SetDelivered(true).Exec(ctx); err != nil {
			return err
		}
		if row.MessageID != 0 && (row.Role == "user" || row.Role == "channel") {
			count, err := tx.Message.Update().Where(chatlog.MessageBatchRows(row.MessageKey), message.DeliveryStateNEQ("read")).
				SetDeliveryState("read").Save(ctx)
			if err != nil {
				return err
			}
			if count > 0 {
				if err := runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "message", row.ID); err != nil {
					return err
				}
			}
		}
	}
	if row.MessageID != 0 {
		if err := tx.TurnInput.Update().Where(turninput.TurnIDEQ(j.Turn), turninput.MessageIDEQ(row.MessageID)).
			SetDelivered(true).Exec(ctx); err != nil {
			return err
		}
	}
	return tx.Submission.Update().Where(submission.KeyEQ(row.ID)).SetStatus(submission.StatusDelivered).Exec(ctx)
}
