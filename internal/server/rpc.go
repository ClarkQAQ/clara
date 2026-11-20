package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	"clara-cloud/ent"
	blobentity "clara-cloud/ent/blob"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/event"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel"
	"clara-cloud/internal/device"
	"clara-cloud/internal/knowledge"
	"clara-cloud/internal/relay"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/secret"
	"connectrpc.com/connect"
)

type Server struct {
	requestExports      exportTickets
	projectInstructions sync.Mutex
	wikiPresence        wikiPresenceHub
	Relay               *relay.Service
	OIDC                *auth.OIDC
	Passkeys            *auth.Passkeys
	EmailChanges        *auth.EmailChanges
	Channels            *channel.Service
	Agents              *agent.Service
	Auth                auth.Service
	Blobs               *blob.Store
	Devices             *device.Service
	Knowledge           *knowledge.Service
	Log                 *slog.Logger
}

var _ clarav1connect.CloudServiceHandler = (*Server)(nil)

func (s *Server) account(ctx context.Context, header http.Header) (*ent.Account, error) {
	account, err := s.Auth.Authenticate(ctx, header.Get("Authorization"))
	return account, s.rpcError(ctx, err)
}

func (s *Server) rpcError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var code connect.Code
	switch {
	case errors.Is(err, auth.ErrCredentials):
		code = connect.CodeUnauthenticated
	case errors.Is(err, auth.ErrRegistration), errors.Is(err, auth.ErrDelegatedSession), errors.Is(err, secret.ErrUnavailable):
		code = connect.CodePermissionDenied
	case errors.Is(err, auth.ErrEmailInUse), errors.Is(err, auth.ErrPasskeyExists), errors.Is(err, fs.ErrExist), errors.Is(err, agent.ErrAutomationInboxConflict):
		code = connect.CodeAlreadyExists
	case ent.IsNotFound(err), errors.Is(err, fs.ErrNotExist):
		code = connect.CodeNotFound
		err = errors.New("未找到资源")
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, auth.ErrDisplayName), errors.Is(err, relay.ErrRoute), errors.Is(err, relay.ErrModel), errors.Is(err, device.ErrInvalid), errors.Is(err, agent.ErrNotOrdinary), errors.Is(err, fs.ErrInvalid),
		errors.Is(err, auth.ErrSecurityPassword), errors.Is(err, auth.ErrPasskeyName), errors.Is(err, auth.ErrPasskeyResponse),
		errors.Is(err, auth.ErrEmailChangeCode), errors.Is(err, auth.ErrEmailChangeAddress), errors.Is(err, auth.ErrOIDCOrigin):
		code = connect.CodeInvalidArgument
	case errors.Is(err, agent.ErrQueueChanged), errors.Is(err, knowledge.ErrConflict):
		code = connect.CodeAborted
	case errors.Is(err, blob.ErrDirectoryNotEmpty), errors.Is(err, agent.ErrQueuePaused), errors.Is(err, agent.ErrLocked), errors.Is(err, agent.ErrContextChanged),
		errors.Is(err, agent.ErrTemporaryConversation), errors.Is(err, agent.ErrAutomationPaused),
		errors.Is(err, agent.ErrAutomationRunRequiresCron), errors.Is(err, agent.ErrAutomationInboxTokenUnreadable),
		errors.Is(err, knowledge.ErrNotEmpty), errors.Is(err, auth.ErrOwnsKnowledgeSpace), errors.Is(err, channel.ErrBotNotConfigured),
		errors.Is(err, auth.ErrSecurityVerification), errors.Is(err, auth.ErrLastLoginMethod), errors.Is(err, auth.ErrPasskeysUnavailable),
		errors.Is(err, auth.ErrPasskeyChallenge), errors.Is(err, auth.ErrEmailChangeUnavailable), errors.Is(err, auth.ErrOIDCProvider):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, agent.ErrTokenQuota), errors.Is(err, blob.ErrQuota), errors.Is(err, auth.ErrEmailChangeCooldown),
		errors.Is(err, auth.ErrPasskeyLimit), errors.Is(err, auth.ErrPasskeyBusy), errors.Is(err, auth.ErrOIDCLimit):
		code = connect.CodeResourceExhausted
	case errors.Is(err, auth.ErrEmailChangeDelivery), errors.Is(err, auth.ErrOIDCUnavailable):
		code = connect.CodeUnavailable
	case errors.Is(err, relay.ErrReferenced), errors.Is(err, relay.ErrUpstreamUnavailable), errors.Is(err, relay.ErrRevision), errors.Is(err, auth.ErrBusy), errors.Is(err, auth.ErrProtected), errors.Is(err, auth.ErrInactive), errors.Is(err, agent.ErrArchived), errors.Is(err, agent.ErrBusy), errors.Is(err, agent.ErrConfirmation), errors.Is(err, agent.ErrStalePlan), errors.Is(err, agent.ErrStaleRetry):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, fs.ErrPermission):
		code = connect.CodePermissionDenied
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		if s.Log != nil {
			s.Log.ErrorContext(ctx, "request failed", "error_type", errorType(err))
		}
		code = connect.CodeInternal
		err = errors.New("服务内部错误")
	}
	return connect.NewError(code, err)
}

func asAccount(value *ent.Account) *v1.Account {
	if value == nil {
		return nil
	}
	return &v1.Account{Id: value.ID, Email: value.Email, DisplayName: value.DisplayName, Admin: value.Admin, DetailsLive: value.DetailsLive, Disabled: value.Disabled, CreatedAt: value.CreatedAt}
}

func asConversation(value *ent.Conversation) *v1.Conversation {
	if value == nil {
		return nil
	}
	return &v1.Conversation{
		Id: value.ID, Title: value.Title, Clara: value.Kind == conversation.KindClara, Archived: value.Archived, HideDetails: value.HideDetails,
		UpdatedAt: value.UpdatedAt, PlanMode: value.Kind == conversation.KindOrdinary && value.PlanMode, Pinned: value.Pinned, Color: value.Color,
		Paused: value.Paused, ModelAlias: value.ModelAlias, ReasoningEffort: value.ReasoningEffort, GroupId: value.GroupID,
		ManualOrder: value.ManualOrder, AvatarPath: value.AvatarPath, Locked: value.Locked, Temporary: value.Temporary,
		BranchSourceId: value.BranchSourceID, BranchSourceTitle: value.BranchSourceTitle, BranchAfterMessageSequence: value.BranchAfterMessageSequence,
		Meta: asConversationMeta(value.Meta),
	}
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
		return nil, agent.ErrInvalid
	}
	return raw, nil
}

func asKnowledgeContext(ref *agent.KnowledgeReference) *v1.KnowledgeReference {
	if ref == nil {
		return nil
	}
	return &v1.KnowledgeReference{SpaceId: ref.SpaceID, PageId: ref.PageID}
}

func asMessage(value *ent.Message) *v1.ChatMessage {
	var files []agent.MessageAttachment
	_ = json.Unmarshal([]byte(value.Attachments), &files)
	message := &v1.ChatMessage{Id: value.Key, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo, CreatedAt: value.CreatedAt, Sequence: value.ID, Disliked: value.Disliked, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState, QuestionQuote: value.QuestionQuote}
	message.Feedback = v1.MessageFeedback(value.Feedback)
	message.FeedbackRevision = value.FeedbackRevision
	references, _ := agent.DecodeKnowledgeReferences(value.KnowledgeReferences)
	message.KnowledgeReferences = asKnowledgeReferences(references)
	knowledgeContext, _ := agent.DecodeKnowledgeContext(value.KnowledgeContext)
	message.KnowledgeContext = asKnowledgeContext(knowledgeContext)
	if value.Role == "user" && message.KnowledgeContext == nil {
		message.KnowledgeContext = &v1.KnowledgeReference{}
	}
	if value.SourceAgentID != "" {
		message.Source = &v1.MessageSource{AgentId: value.SourceAgentID, Name: value.SourceName}
	}
	if value.Role == "callback" {
		var event agent.DelegationEvent
		if json.Unmarshal([]byte(value.Callback), &event) == nil {
			message.Callback = &v1.DelegationCallback{DispatchId: event.DispatchID, ConversationId: event.ConversationID, Title: event.Title, TurnId: event.TurnID, MessageId: event.MessageID, Status: event.Status, Read: event.Read, Answer: event.Answer, Error: event.Error, QuestionSequence: event.QuestionSequence, QuestionsJson: string(event.Questions)}
			for _, file := range event.Attachments {
				message.Callback.Attachments = append(message.Callback.Attachments, &v1.FileAttachment{Path: file.Path, Name: file.Name})
			}
		}
	}
	if value.PlanProposal {
		if proposal, ok := agent.ParseProposal(value.Body); ok {
			message.Proposal = &v1.ProposedPlan{Markdown: proposal.Markdown, Before: proposal.Before, After: proposal.After}
		}
	}
	for _, file := range files {
		message.Attachments = append(message.Attachments, &v1.FileAttachment{Path: file.Path, Name: file.Name})
	}
	return message
}

func asKnowledgeReferences(references []agent.KnowledgeReference) []*v1.KnowledgeReference {
	var result []*v1.KnowledgeReference
	for _, ref := range references {
		result = append(result, &v1.KnowledgeReference{SpaceId: ref.SpaceID, PageId: ref.PageID})
	}
	return result
}

func asEvent(value *ent.Event) *v1.Event {
	event := &v1.Event{Sequence: value.ID, TurnId: value.TurnID, Kind: value.Kind, Text: value.Body}
	if value.Kind == "tool.call" || value.Kind == "tool.result" {
		event.Text = ""
		var activity agent.ToolActivity
		if json.Unmarshal([]byte(value.Body), &activity) == nil {
			if value.Kind == "tool.call" {
				activity.Call = value.ID
			}
			event.Tool = &v1.ToolActivity{CallSequence: activity.Call, Name: activity.Name, Category: activity.Category,
				Label: activity.Label, Status: activity.Status}
		}
	}
	return event
}

func response[T any](msg *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) Register(ctx context.Context, req *connect.Request[v1.RegisterRequest]) (*connect.Response[v1.RegisterResponse], error) {
	account, err := s.Auth.Register(ctx, req.Msg.Email, req.Msg.Password)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	token, err := s.Auth.Issue(ctx, account.ID)
	return response(&v1.RegisterResponse{Token: token, Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) Login(ctx context.Context, req *connect.Request[v1.LoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	account, err := s.Auth.Login(ctx, req.Msg.Email, req.Msg.Password)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	token, err := s.Auth.IssuePasswordSession(ctx, account)
	return response(&v1.LoginResponse{Token: token, Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) Logout(ctx context.Context, req *connect.Request[v1.LogoutRequest]) (*connect.Response[v1.LogoutResponse], error) {
	return response(&v1.LogoutResponse{}, s.rpcError(ctx, s.Auth.Revoke(ctx, req.Header().Get("Authorization"))))
}

func (s *Server) GetAccount(ctx context.Context, req *connect.Request[v1.GetAccountRequest]) (*connect.Response[v1.GetAccountResponse], error) {
	account, err := s.account(ctx, req.Header())
	return response(&v1.GetAccountResponse{Account: asAccount(account)}, err)
}

func (s *Server) UpdateAccount(ctx context.Context, req *connect.Request[v1.UpdateAccountRequest]) (*connect.Response[v1.UpdateAccountResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	account, err = s.Auth.DB.Account.UpdateOneID(account.ID).SetDetailsLive(req.Msg.DetailsLive).Save(ctx)
	return response(&v1.UpdateAccountResponse{Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) ListConversations(ctx context.Context, req *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	items, err := listedConversations(ctx, s.Auth.DB.Client, account.ID)
	msg := &v1.ListConversationsResponse{}
	for _, item := range items {
		msg.Conversations = append(msg.Conversations, asConversation(item))
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) CreateConversation(ctx context.Context, req *connect.Request[v1.CreateConversationRequest]) (*connect.Response[v1.CreateConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	meta, err := rawConversationMeta(req.Msg.Meta)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	if req.Msg.Temporary {
		if req.Msg.Clara || req.Msg.ProjectId != "" {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
		value, err := s.Agents.CreateTemporaryConversation(ctx, account.ID, req.Msg.Title, req.Msg.RequestId, meta)
		return response(&v1.CreateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
	}
	value, err := s.Agents.CreateInProject(ctx, account.ID, req.Msg.Title, req.Msg.Clara, req.Msg.ProjectId, req.Msg.RequestId, meta)
	return response(&v1.CreateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}

func (s *Server) UpdateConversation(ctx context.Context, req *connect.Request[v1.UpdateConversationRequest]) (*connect.Response[v1.UpdateConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	patch, err := rawConversationMeta(msg.MetaPatch)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	value, err := s.Agents.Update(ctx, account.ID, msg.Id, msg.Title, msg.Archived, msg.HideDetails, false, patch)
	return response(&v1.UpdateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteConversation(ctx context.Context, req *connect.Request[v1.DeleteConversationRequest]) (*connect.Response[v1.DeleteConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.DeleteConversationResponse{}, s.rpcError(ctx, s.Agents.Delete(ctx, account.ID, req.Msg.Id, false)))
}

func asModelSelection(selection *v1.ModelSelection) *agent.ModelSelection {
	if selection == nil {
		return nil
	}
	return &agent.ModelSelection{Alias: selection.Alias, Effort: selection.Effort}
}

func (s *Server) SendMessage(ctx context.Context, req *connect.Request[v1.SendMessageRequest]) (*connect.Response[v1.SendMessageResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	skills := make([]agent.ComposerSkill, 0, len(msg.Skills))
	for _, skill := range msg.Skills {
		skills = append(skills, agent.ComposerSkill{Name: skill.Name, Path: skill.Path})
	}
	refs := make([]agent.KnowledgeReference, 0, len(msg.KnowledgeReferences))
	for _, ref := range msg.KnowledgeReferences {
		refs = append(refs, agent.KnowledgeReference{SpaceID: ref.GetSpaceId(), PageID: ref.GetPageId()})
	}
	var knowledgeContext *agent.KnowledgeReference
	if msg.KnowledgeContext != nil {
		knowledgeContext = &agent.KnowledgeReference{SpaceID: msg.KnowledgeContext.SpaceId, PageID: msg.KnowledgeContext.PageId}
	}
	result, err := s.Agents.Submit(ctx, account.ID, msg.Id, agent.SubmitInput{
		Text: msg.Text, ReplyTo: msg.ReplyTo, RequestID: msg.RequestId, Paths: msg.AttachmentPaths,
		Selection: asModelSelection(msg.ModelSelection), Mode: msg.Mode, QueueAction: msg.QueueAction, QueueVersion: msg.QueueVersion,
		Draft: msg.Draft, Skills: skills, WithdrawnMessageID: msg.WithdrawnMessageId,
		KnowledgeReferences: refs, KnowledgeEdit: msg.KnowledgeEdit, KnowledgeContext: knowledgeContext,
	})
	return response(&v1.SendMessageResponse{TurnId: result.TurnID, MessageId: result.MessageID, Status: result.Status}, s.rpcError(ctx, err))
}

func (s *Server) StopTurn(ctx context.Context, req *connect.Request[v1.StopTurnRequest]) (*connect.Response[v1.StopTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.ContextOperationId != "" {
		err := s.Agents.StopContextOperation(ctx, account.ID, req.Msg.Id, req.Msg.ContextOperationId)
		return response(&v1.StopTurnResponse{}, s.rpcError(ctx, err))
	}
	return response(&v1.StopTurnResponse{}, s.rpcError(ctx, s.Agents.Stop(ctx, account.ID, req.Msg.Id, false, req.Msg.TurnId)))
}

func (s *Server) GetTimeline(ctx context.Context, req *connect.Request[v1.GetTimelineRequest]) (*connect.Response[v1.GetTimelineResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg, err := s.getTimeline(ctx, account.ID, req.Msg, nil)
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) WatchConversation(ctx context.Context, req *connect.Request[v1.WatchConversationRequest], stream *connect.ServerStream[v1.WatchConversationResponse]) error {
	return s.watchTimeline(ctx, req.Header(), req.Msg.Id, req.Msg.After, func(event *v1.Event) error { return stream.Send(&v1.WatchConversationResponse{Event: event}) })
}

func (s *Server) watchTimeline(ctx context.Context, headers http.Header, owner string, after int64, send func(*v1.Event) error) error {
	account, err := s.account(ctx, headers)
	if err != nil {
		return err
	}
	if _, err := s.Agents.Get(ctx, account.ID, owner); err != nil {
		return s.rpcError(ctx, err)
	}
	cursor := after
	if cursor < 0 {
		return s.rpcError(ctx, agent.ErrInvalid)
	}
	store := s.Auth.DB
	changes, stop := store.WatchTimeline(owner)
	defer stop()
	revalidate := time.NewTicker(15 * time.Second)
	defer revalidate.Stop()
	if err := s.drainTimelineEvents(ctx, account.ID, owner, &cursor, send); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changes:
			if err := s.drainTimelineEvents(ctx, account.ID, owner, &cursor, send); err != nil {
				return err
			}
		case <-revalidate.C:
			if _, err := s.account(ctx, headers); err != nil {
				return err
			}
			if err := s.drainTimelineEvents(ctx, account.ID, owner, &cursor, send); err != nil {
				return err
			}
			if err := send(nil); err != nil {
				return err
			}
		}
	}
}

func (s *Server) drainTimelineEvents(ctx context.Context, account, owner string, cursor *int64, send func(*v1.Event) error) error {
	for {
		var floor int64
		var events []*ent.Event
		err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
			row, err := tx.Conversation.Query().Where(conversation.IDEQ(owner), conversation.AccountIDEQ(account)).
				Select(conversation.FieldStreamFloor).Only(ctx)
			if err != nil {
				return err
			}
			floor = row.StreamFloor
			if *cursor >= floor {
				events, err = tx.Event.Query().Where(event.ConversationIDEQ(owner), event.IDGT(*cursor)).
					Order(ent.Asc(event.FieldID)).Limit(128).All(ctx)
			}
			return err
		})
		if err != nil {
			return s.rpcError(ctx, err)
		}
		if *cursor < floor {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("事件游标已过期，请重新读取会话"))
		}
		for _, item := range events {
			if item.Kind != agent.FaceExpressionEventKind || agent.ActiveFaceExpressionEvent(item.Body, time.Now().UnixMilli()) {
				if err := send(asEvent(item)); err != nil {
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

func (s *Server) SearchMessages(ctx context.Context, req *connect.Request[v1.SearchMessagesRequest]) (*connect.Response[v1.SearchMessagesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	rows, err := s.Agents.Search(ctx, account.ID, req.Msg.Term)
	msg := &v1.SearchMessagesResponse{}
	for _, value := range rows {
		msg.Hits = append(msg.Hits, &v1.SearchHit{ConversationId: value.ConversationID, Title: value.Title, Message: &v1.ChatMessage{
			Id: value.ID, Sequence: value.Sequence, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo, CreatedAt: value.CreatedAt, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState, Source: &v1.MessageSource{AgentId: value.SourceAgentID, Name: value.SourceName}, QuestionQuote: value.QuestionQuote,
		}})
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) ListFiles(ctx context.Context, req *connect.Request[v1.ListFilesRequest]) (*connect.Response[v1.ListFilesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path := req.Msg.Path
	if path == "" {
		path = "/"
	}
	list, err := s.Blobs.Search(ctx, account.ID, path, req.Msg.Term)
	msg := &v1.ListFilesResponse{}
	for _, value := range list {
		item := &v1.File{Path: value.Path, Directory: value.Mode.IsDir(), Size: value.Size, ModifiedAt: value.Modified.UnixMilli()}
		if blob.FilePathShareable(value.Path) {
			item.EntryId = value.ID
		}
		msg.Files = append(msg.Files, item)
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) ListDevices(ctx context.Context, req *connect.Request[v1.ListDevicesRequest]) (*connect.Response[v1.ListDevicesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	list, err := s.Devices.List(ctx, account.ID)
	msg := &v1.ListDevicesResponse{PublicKey: s.Devices.PublicKey()}
	for _, value := range list {
		msg.Devices = append(msg.Devices, &v1.Device{Alias: value.Alias, Address: value.Address, Username: value.Username, Fingerprint: value.Fingerprint, Enabled: value.Enabled, CheckedAt: value.CheckedAt, Connected: value.Connected})
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) PutDevice(ctx context.Context, req *connect.Request[v1.PutDeviceRequest]) (*connect.Response[v1.PutDeviceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value := req.Msg.Device
	if value == nil {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	err = s.Devices.Put(ctx, device.Config{AccountID: account.ID, Alias: value.Alias, Address: value.Address, Username: value.Username, Fingerprint: value.Fingerprint, Enabled: value.Enabled})
	return response(&v1.PutDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) GetDiagnostics(ctx context.Context, req *connect.Request[v1.GetDiagnosticsRequest]) (*connect.Response[v1.GetDiagnosticsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if !account.Admin {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("需要管理员权限"))
	}
	msg := &v1.GetDiagnosticsResponse{}
	err = s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		accounts, err := tx.Account.Query().Count(ctx)
		if err != nil {
			return err
		}
		msg.Accounts = int64(accounts)
		var states []struct {
			State run.State
			Count int64
		}
		err = tx.Run.Query().Where(run.StateIn(run.StateQueued, run.StateRunning)).
			GroupBy(run.FieldState).Aggregate(ent.Count()).Scan(ctx, &states)
		if err != nil {
			return err
		}
		for _, row := range states {
			switch row.State {
			case run.StateQueued:
				msg.Queued = row.Count
			case run.StateRunning:
				msg.Running = row.Count
			}
		}
		var totals []struct {
			Count int64
			Sum   *int64
		}
		if err := tx.Blob.Query().Aggregate(ent.Count(), ent.Sum(blobentity.FieldSize)).Scan(ctx, &totals); err != nil {
			return err
		}
		msg.Blobs = totals[0].Count
		if totals[0].Sum != nil {
			msg.BlobBytes = *totals[0].Sum
		}
		return nil
	})
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) AnswerQuestion(ctx context.Context, req *connect.Request[v1.AnswerQuestionRequest]) (*connect.Response[v1.AnswerQuestionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	err = s.Agents.Answer(ctx, account.ID, msg.Id, msg.TurnId, msg.QuestionSequence, msg.Answers, agent.QuestionAnswerOptions{
		SkippedIDs: msg.SkippedQuestionIds,
		Dismiss:    msg.Dismiss,
	})
	return response(&v1.AnswerQuestionResponse{}, s.rpcError(ctx, err))
}

func (s *Server) GetSpeech(ctx context.Context, req *connect.Request[v1.GetSpeechRequest]) (*connect.Response[v1.GetSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := &v1.GetSpeechResponse{Selected: account.SpeechVoice}
	if s.Agents.Speech != nil && s.Agents.Speech.Enabled() {
		msg.Voices = s.Agents.Speech.Aliases()
		if msg.Selected == "" {
			msg.Selected = s.Agents.Speech.DefaultAlias()
		}
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) SetSpeech(ctx context.Context, req *connect.Request[v1.SetSpeechRequest]) (*connect.Response[v1.SetSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Agents.Speech == nil || !s.Agents.Speech.Enabled() {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	if _, err := s.Agents.Speech.Resolve(req.Msg.Voice); err != nil {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	err = s.Auth.DB.Account.UpdateOneID(account.ID).SetSpeechVoice(req.Msg.Voice).Exec(ctx)
	return response(&v1.SetSpeechResponse{}, s.rpcError(ctx, err))
}

func (s *Server) SynthesizeSpeech(ctx context.Context, req *connect.Request[v1.SynthesizeSpeechRequest]) (*connect.Response[v1.SynthesizeSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path, err := s.Agents.Synthesize(ctx, account.ID, "", req.Msg.Text)
	return response(&v1.SynthesizeSpeechResponse{Path: path}, s.rpcError(ctx, err))
}

func (s *Server) ProbeDevice(ctx context.Context, req *connect.Request[v1.ProbeDeviceRequest]) (*connect.Response[v1.ProbeDeviceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	connected, err := s.Devices.Probe(ctx, account.ID, req.Msg.Alias)
	return response(&v1.ProbeDeviceResponse{Connected: connected}, s.rpcError(ctx, err))
}
