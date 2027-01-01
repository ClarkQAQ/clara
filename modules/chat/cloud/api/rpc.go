package chatapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	v1 "clara/internal/rpc/cloud/v1"
	messaging "clara/internal/selected/channels/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/cloud/cloud/endpoint"
	speechtools "clara/internal/selected/media/agent/speech"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

func AsConversation(value *ent.Conversation) *v1.Conversation {
	if value == nil {
		return nil
	}
	clara := value.Kind == conversation.KindClara
	avatarPath := value.AvatarPath
	if clara {
		avatarPath = chats.ResolvePersonalAgentAvatarPath(avatarPath)
	}
	result := &v1.Conversation{
		Id: value.ID, Title: value.Title, Clara: clara, Archived: value.Archived, HideDetails: value.HideDetails,
		UpdatedAt: value.UpdatedAt, PlanMode: value.Kind == conversation.KindOrdinary && value.PlanMode, Pinned: value.Pinned, Color: value.Color,
		Paused: value.Paused, ModelAlias: value.ModelAlias, ReasoningEffort: value.ReasoningEffort, RuntimeMode: value.RuntimeMode, GroupId: value.GroupID,
		ManualOrder: value.ManualOrder, AvatarPath: avatarPath, Locked: value.Locked, Temporary: value.Temporary,
		BranchSourceId: value.BranchSourceID, BranchSourceTitle: value.BranchSourceTitle, BranchAfterMessageSequence: value.BranchAfterMessageSequence,
		Meta: asConversationMeta(value.Meta),
	}
	if value.Temporary {
		result.TemporaryPersonalization = value.TemporaryPersonalization
	}
	return result
}

func asConversationMeta(raw json.RawMessage) *structpb.Struct {
	value := &structpb.Struct{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, value)
	}
	return value
}

func rawConversationMeta(value *structpb.Struct) (json.RawMessage, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, host.ErrInvalid
	}
	return raw, nil
}

func asKnowledgeContext(ref *chatlog.KnowledgeReference) *v1.KnowledgeReference {
	if ref == nil {
		return nil
	}
	if ref.Record != "" {
		out := new(v1.KnowledgeReference)
		if err := protojson.Unmarshal([]byte(ref.Record), out); err != nil {
			return nil
		}
		return out
	}
	return &v1.KnowledgeReference{PageId: ref.PageID}
}

func fromKnowledgeContext(value *v1.KnowledgeReference) (*chatlog.KnowledgeReference, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := protojson.Marshal(value)
	if err != nil {
		return nil, err
	}
	var ref chatlog.KnowledgeReference
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, err
	}
	return &ref, nil
}

func asMessage(value *ent.Message) *v1.ChatMessage {
	message := &v1.ChatMessage{Id: value.Key, TurnId: value.TurnID, Role: value.Role, Text: chatlog.VisibleMessageText(value), ReplyTo: chatlog.VisibleReplyTo(value), CreatedAt: value.CreatedAt, Sequence: value.ID, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState, QuestionReplies: asQuestionReplies(value.QuestionReplies), QuestionQuote: value.QuestionQuote}
	message.SendKey = sendMessageKey(value.Key, value.SendKey)
	message.ComposerContent = AsComposerContent(value.ComposerContent)
	if file, err := chatlog.MessageFile(value); err == nil && file != nil {
		message.Attachment = AsFileAttachment(file)
		if value.Role != "user" || value.ChannelID != "web" || value.SendKey != "" {
			message.Text = ""
		}
	}
	message.SpeechEligible = speechtools.MessageSpeechText(value) != ""
	message.Feedback = v1.MessageFeedback(value.Feedback)
	message.FeedbackRevision = value.FeedbackRevision
	references, _ := chatlog.DecodeKnowledgeReferences(value.KnowledgeReferences)
	message.KnowledgeReferences = asKnowledgeReferences(references)
	knowledgeContext, _ := chatlog.DecodeKnowledgeContext(value.KnowledgeContext)
	message.KnowledgeContext = asKnowledgeContext(knowledgeContext)
	if value.Role == "user" && message.KnowledgeContext == nil {
		message.KnowledgeContext = &v1.KnowledgeReference{}
	}
	if value.SourceAgentID != "" {
		message.Source = &v1.MessageSource{AgentId: value.SourceAgentID, Name: value.SourceName}
	}
	if value.Role == "callback" {
		var event chats.DelegationEvent
		if json.Unmarshal([]byte(value.Callback), &event) == nil {
			failure, detail := endpoint.StoredError(event.Error)
			message.Callback = &v1.DelegationCallback{DispatchId: event.DispatchID, ConversationId: event.ConversationID, Title: event.Title, TurnId: event.TurnID, MessageId: event.MessageID, Status: event.Status, Read: event.Read, Answer: event.Answer, Error: failure, ErrorDetail: detail, QuestionSequence: event.QuestionSequence, QuestionsJson: string(event.Questions)}
			for _, file := range event.Attachments {
				message.Callback.Attachments = append(message.Callback.Attachments, AsFileAttachment(&file))
			}
		}
	}
	if value.PlanProposal {
		proposal, ok := chats.ParseProposal(value.Body)
		if !ok {
			proposal.Markdown = value.Body
		}
		message.Proposal = &v1.ProposedPlan{Markdown: proposal.Markdown, Before: proposal.Before, After: proposal.After}
	}
	return message
}

func AsFileAttachment(file *chatlog.MessageAttachment) *v1.FileAttachment {
	if file == nil {
		return nil
	}
	return &v1.FileAttachment{Path: file.Path, Name: file.Name, FileId: blob.ChatFileID(file.Path), Directory: file.Directory, SendType: string(file.SendType), LinkId: file.LinkID}
}

func sendMessageKey(key, sendKey string) string {
	if sendKey == "" {
		return key
	}
	return sendKey
}

func asKnowledgeReferences(references []chatlog.KnowledgeReference) []*v1.KnowledgeReference {
	var result []*v1.KnowledgeReference
	for _, ref := range references {
		if value := asKnowledgeContext(&ref); value != nil {
			result = append(result, value)
		}
	}
	return result
}

func AsEvent(value *ent.Event) *v1.Event {
	event := &v1.Event{Sequence: value.ID, CreatedAt: value.CreatedAt, TurnId: value.TurnID, Kind: value.Kind, Text: value.Body}
	if prompt := chats.QuestionMessage(value); prompt != nil {
		event.QuestionMessage = asMessage(prompt)
	}
	if value.Kind == chats.ModelSelectionChanged {
		event.Text = ""
		var change chats.ModelChange
		if json.Unmarshal([]byte(value.Body), &change) == nil {
			selection := func(item composer.ModelSelection) *v1.ModelSelection {
				item = chats.NormalizeSelection(item)
				return &v1.ModelSelection{Alias: item.Alias, Effort: item.Effort, RuntimeMode: item.RuntimeMode}
			}
			event.ModelChange = &v1.ModelSelectionChange{
				AfterMessageSequence: value.AfterMessageSequence, CreatedAt: value.CreatedAt,
				Previous: selection(change.Previous), Current: selection(change.Current), Inherited: change.Inherited,
			}
		}
	}
	if value.Kind == "tool.call" || value.Kind == "tool.result" || value.Kind == "tool.output" {
		event.Text = ""
		var activity activity.ToolActivity
		if json.Unmarshal([]byte(value.Body), &activity) == nil {
			if value.Kind == "tool.call" {
				activity.Call = value.ID
			}
			event.Tool = &v1.ToolActivity{CallSequence: activity.Call, Name: activity.Name, Category: activity.Category,
				Label: activity.Label, Status: activity.Status, CallId: activity.CallID, ParentCallId: activity.ParentCallID,
				ScriptId: activity.ScriptID, Preview: activity.Preview, Offset: activity.Offset, Delta: activity.Delta, Incomplete: activity.Incomplete, Group: activity.Group, OutputBytes: activity.OutputBytes, ExitCode: activity.ExitCode}
		}
	}
	return event
}

func (s ChatAPI) ListConversations(ctx context.Context, req *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ListConversationsResponse, error) {
		var items []*ent.Conversation
		var err error
		if req.Msg.Record != nil {
			ref, e := fromKnowledgeContext(req.Msg.Record)
			if e != nil || ref.Record == "" {
				return nil, host.ErrInvalid
			}
			err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
				fields, _, err := ref.ResolveRecord(ctx, tx.Client(), accountID)
				if err != nil {
					return err
				}
				items, err = recordConversations(ctx, tx.Client(), accountID, fields, chatlog.RecordHooks(fields))
				return err
			})
		} else {
			items, err = listedConversations(ctx, s.Auth.DB.Client, accountID)
		}
		msg := &v1.ListConversationsResponse{}
		msg.Conversations = endpoint.AppendMapped(msg.Conversations, items, AsConversation)
		return msg, err
	})
}

func (s ChatAPI) CreateConversation(ctx context.Context, req *connect.Request[v1.CreateConversationRequest]) (*connect.Response[v1.CreateConversationResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	meta, err := rawConversationMeta(req.Msg.Meta)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	value, err := s.Agents.Conversations.CreateConversationWithFallback(ctx, account.ID, req.Msg.Title, req.Msg.FallbackTitle,
		req.Msg.Clara, req.Msg.ProjectId, req.Msg.RequestId, req.Msg.Temporary, meta, chats.ConversationCreationOptions{
			PlanMode: req.Msg.PlanMode, TemporaryPersonalization: req.Msg.TemporaryPersonalization,
		})
	return endpoint.Response(&v1.CreateConversationResponse{Conversation: AsConversation(value)}, s.RPCError(ctx, err))
}

func (s ChatAPI) UpdateConversation(ctx context.Context, req *connect.Request[v1.UpdateConversationRequest]) (*connect.Response[v1.UpdateConversationResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	patch, err := rawConversationMeta(msg.MetaPatch)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	value, err := s.Agents.Conversations.Update(ctx, account.ID, msg.Id, msg.Title, msg.Archived, msg.HideDetails, false, patch)
	return endpoint.Response(&v1.UpdateConversationResponse{Conversation: AsConversation(value)}, s.RPCError(ctx, err))
}

func (s ChatAPI) DeleteConversation(ctx context.Context, req *connect.Request[v1.DeleteConversationRequest]) (*connect.Response[v1.DeleteConversationResponse], error) {
	return endpoint.AccountAction[v1.DeleteConversationResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Conversations.DeleteConversation(ctx, accountID, req.Msg.Id, req.Msg.DeleteFiles)
	})
}

func asModelSelection(selection *v1.ModelSelection) *composer.ModelSelection {
	if selection == nil {
		return nil
	}
	return &composer.ModelSelection{Alias: selection.Alias, Effort: selection.Effort, RuntimeMode: selection.RuntimeMode}
}

func (s ChatAPI) SendMessage(ctx context.Context, req *connect.Request[v1.SendMessageRequest]) (*connect.Response[v1.SendMessageResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	skills := make([]chatlog.ComposerSkill, 0, len(msg.Skills))
	for _, skill := range msg.Skills {
		skills = append(skills, chatlog.ComposerSkill{Name: skill.Name, Path: skill.Path})
	}
	refs := make([]chatlog.KnowledgeReference, 0, len(msg.KnowledgeReferences))
	for _, ref := range msg.KnowledgeReferences {
		value, err := fromKnowledgeContext(ref)
		if err != nil || value == nil {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
		refs = append(refs, *value)
	}
	knowledgeContext, err := fromKnowledgeContext(msg.KnowledgeContext)
	if err != nil {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	result, err := s.Agents.Conversations.Submit(ctx, account.ID, msg.Id, chats.SubmitInput{
		Text: msg.Text, ReplyTo: msg.ReplyTo, RequestID: msg.RequestId, Paths: msg.AttachmentPaths,
		Selection: asModelSelection(msg.ModelSelection), Mode: msg.Mode, QueueAction: msg.QueueAction, QueueVersion: msg.QueueVersion,
		Draft: msg.Draft, ComposerContent: composerContent(msg.ComposerContent), Skills: skills, WithdrawnMessageID: msg.WithdrawnMessageId,
		KnowledgeReferences: refs, KnowledgeContext: knowledgeContext,
	})
	return endpoint.Response(&v1.SendMessageResponse{TurnId: result.TurnID, MessageId: result.MessageID, Status: result.Status}, s.RPCError(ctx, err))
}

func (s ChatAPI) StopTurn(ctx context.Context, req *connect.Request[v1.StopTurnRequest]) (*connect.Response[v1.StopTurnResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.ContextOperationId != "" {
		err := s.Agents.Context.Stop(ctx, account.ID, req.Msg.Id, req.Msg.ContextOperationId)
		return endpoint.Response(&v1.StopTurnResponse{}, s.RPCError(ctx, err))
	}
	return endpoint.Response(&v1.StopTurnResponse{}, s.RPCError(ctx, s.Agents.Conversations.Stop(ctx, account.ID, req.Msg.Id, false, req.Msg.TurnId)))
}

func (s ChatAPI) GetTimeline(ctx context.Context, req *connect.Request[v1.GetTimelineRequest]) (*connect.Response[v1.GetTimelineResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.GetTimelineResponse, error) {
		msg, err := s.ReadTimeline(ctx, accountID, req.Msg, nil)
		return msg, err
	})
}

func (s ChatAPI) WatchConversation(ctx context.Context, req *connect.Request[v1.WatchConversationRequest], stream *connect.ServerStream[v1.WatchConversationResponse]) error {
	return s.WatchTimeline(ctx, req.Header(), req.Msg.Id, req.Msg.After, func(event *v1.Event) error {
		if req.Msg.AnswerOnly && event != nil && !endpoint.AnswerPreview(event) {
			return nil
		}
		return stream.Send(&v1.WatchConversationResponse{Event: event})
	})
}

func (s ChatAPI) WatchTimeline(ctx context.Context, headers http.Header, owner string, after int64, send func(*v1.Event) error) error {
	account, err := s.Account(ctx, headers)
	if err != nil {
		return err
	}
	if _, err := s.Agents.Conversations.Get(ctx, account.ID, owner); err != nil {
		return s.RPCError(ctx, err)
	}
	cursor := after
	if cursor < 0 {
		return s.RPCError(ctx, host.ErrInvalid)
	}
	store := s.Auth.DB
	changes, stop := store.WatchTimeline(owner)
	defer stop()
	revalidate := time.NewTicker(15 * time.Second)
	defer revalidate.Stop()
	if err := s.DrainTimelineEvents(ctx, account.ID, owner, &cursor, send); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changes:
			if err := s.DrainTimelineEvents(ctx, account.ID, owner, &cursor, send); err != nil {
				return err
			}
		case <-revalidate.C:
			if _, err := s.Account(ctx, headers); err != nil {
				return err
			}
			if err := send(nil); err != nil {
				return err
			}
		}
	}
}

func (s ChatAPI) DrainTimelineEvents(ctx context.Context, account, owner string, cursor *int64, send func(*v1.Event) error) error {
	for {
		var floor int64
		var kind conversation.Kind
		var events []*ent.Event
		err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
			row, err := tx.Conversation.Query().Where(conversation.IDEQ(owner), conversation.AccountIDEQ(account)).
				Select(conversation.FieldStreamFloor, conversation.FieldKind).Only(ctx)
			if err != nil {
				return err
			}
			floor, kind = row.StreamFloor, row.Kind
			if *cursor >= floor {
				events, err = tx.Event.Query().Where(event.ConversationIDEQ(owner), event.IDGT(*cursor), event.KindNEQ("team.detail")).
					Order(ent.Asc(event.FieldID)).Limit(128).All(ctx)
			}
			return err
		})
		if err != nil {
			return s.RPCError(ctx, err)
		}
		if *cursor < floor {
			return endpoint.PublicConnectError(connect.CodeFailedPrecondition, "timeline_cursor_expired", "The event cursor has expired. Reload the conversation")
		}
		for _, item := range events {
			if item.Kind != msgcontract.FaceExpressionEventKind ||
				(kind == conversation.KindClara && messaging.ActiveFaceExpressionEvent(item.Body, time.Now().UnixMilli())) {
				if err := send(AsEvent(item)); err != nil {
					return err
				}
			}
			*cursor = item.ID
		}
		if len(events) < 128 {
			return nil
		}
	}
}

func (s ChatAPI) SearchMessages(ctx context.Context, req *connect.Request[v1.SearchMessagesRequest]) (*connect.Response[v1.SearchMessagesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := &v1.SearchMessagesResponse{}
	var rows []chatsearch.SearchHit
	search := chatsearch.ConversationSearch{Query: req.Msg.Term, Cursor: req.Msg.Cursor, Limit: int(req.Msg.Limit)}
	if req.Msg.GroupByConversation {
		rows, msg.NextCursor, err = s.Agents.Search.Conversations(ctx, account.ID, req.Msg.ExcludeConversationId, search)
	} else {
		rows, msg.NextCursor, err = s.Agents.Search.Messages(ctx, account.ID, search)
	}
	for _, value := range rows {
		hit := &v1.SearchHit{ConversationId: value.ConversationID, Title: value.Title}
		if value.Sequence != 0 {
			hit.Message = &v1.ChatMessage{
				Id: value.ID, Sequence: value.Sequence, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo,
				CreatedAt: value.CreatedAt, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState,
				Source: &v1.MessageSource{AgentId: value.SourceAgentID, Name: value.SourceName}, QuestionReplies: asQuestionReplies(value.QuestionReplies), QuestionQuote: value.QuestionQuote,
				Attachment: AsFileAttachment(value.Attachment), SendKey: sendMessageKey(value.ID, value.SendKey), ComposerContent: AsComposerContent(value.ComposerContent),
			}
		}
		msg.Hits = append(msg.Hits, hit)
	}
	return endpoint.Response(msg, s.RPCError(ctx, err))
}

func (s ChatAPI) AnswerQuestion(ctx context.Context, req *connect.Request[v1.AnswerQuestionRequest]) (*connect.Response[v1.AnswerQuestionResponse], error) {
	return endpoint.AccountAction[v1.AnswerQuestionResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		msg := req.Msg
		return s.Agents.Conversations.Answer(ctx, accountID, msg.Id, msg.TurnId, msg.QuestionSequence, msg.Answers, chats.QuestionAnswerOptions{
			SkippedIDs: msg.SkippedQuestionIds,
			Dismiss:    msg.Dismiss,
		})
	})
}
