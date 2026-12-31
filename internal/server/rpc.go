package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	ent "clara/ent/cloud"
	blobentity "clara/ent/cloud/blob"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/agent"
	"clara/internal/agent/activity"
	automations "clara/internal/agent/automation"
	chats "clara/internal/agent/conversation"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	"clara/internal/agent/inspection"
	chatsearch "clara/internal/agent/search"
	"clara/internal/agent/tools/messaging"
	msgcontract "clara/internal/agent/tools/messaging/contract"
	speechtools "clara/internal/agent/tools/speech"
	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/authzen"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/calendar"
	"clara/internal/channel"
	"clara/internal/composer"
	"clara/internal/container"
	"clara/internal/device"
	"clara/internal/knowledge"
	"clara/internal/relay"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/secret"
	store "clara/internal/store/cloud"
	"clara/pkg/tool/tts"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"
)

type Server struct {
	Containers     *container.Service `do:""`
	Billing        *billing.Service   `do:""`
	requestExports exportTickets
	pagePresence   pagePresenceHub
	pageEvents     pageConnections
	Relay          *relay.Service
	OIDC           *auth.OIDC         `do:""`
	Passkeys       *auth.Passkeys     `do:""`
	EmailChanges   *auth.EmailChanges `do:""`
	Channels       *channel.Service   `do:""`
	Agents         *agent.Service     `do:""`
	Auth           auth.Service       `do:""`
	Blobs          *blob.Store        `do:""`
	Calendar       *calendar.Service  `do:""`
	Devices        *device.Service    `do:""`
	Knowledge      *knowledge.Service `do:""`
	Log            *slog.Logger       `do:""`
}

var _ cloudv1connect.CloudServiceHandler = (*Server)(nil)

func (s *Server) account(ctx context.Context, header http.Header) (store.AccountProfile, error) {
	account, err := s.Auth.AuthenticateSession(ctx, header.Get("Authorization"))
	return account, s.rpcError(ctx, err)
}

func accountRPC[T any](ctx context.Context, s *Server, header http.Header, run func(string) (*T, error)) (*connect.Response[T], error) {
	account, err := s.account(ctx, header)
	if err != nil {
		return nil, err
	}
	msg, err := run(account.ID)
	return response(msg, s.rpcError(ctx, err))
}

func accountAction[T any](ctx context.Context, s *Server, header http.Header, run func(string) error) (*connect.Response[T], error) {
	return accountRPC(ctx, s, header, func(id string) (*T, error) {
		return new(T), run(id)
	})
}

func (s *Server) liveAccount(ctx context.Context, header interface{ Get(string) string }) (*ent.Account, error) {
	account, err := s.Auth.Authenticate(ctx, header.Get("Authorization"))
	return account, s.rpcError(ctx, err)
}

func (s *Server) rpcError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if detail, ok := apperror.Details(err); ok {
		switch detail.Reason {
		case device.DesktopNotDispatched, device.DesktopOutcomeUnknown, device.DesktopReadIncomplete, device.DesktopOutputIncomplete, "device_offline":
			return connectError(connect.CodeUnavailable, err)
		case device.DesktopSessionChanged, device.DesktopPaused:
			return connectError(connect.CodeFailedPrecondition, err)
		}
	}
	var code connect.Code
	switch {
	case errors.Is(err, auth.ErrCredentials):
		code = connect.CodeUnauthenticated
	case errors.Is(err, host.ErrPersonalAgent), errors.Is(err, auth.ErrRegistration), errors.Is(err, auth.ErrDelegatedSession), errors.Is(err, secret.ErrUnavailable):
		code = connect.CodePermissionDenied
	case errors.Is(err, authzen.ErrDenied), errors.Is(err, auth.ErrNostrDisabled), errors.Is(err, relay.ErrCodexLoginDenied):
		code = connect.CodePermissionDenied
	case errors.Is(err, auth.ErrEmailInUse), errors.Is(err, auth.ErrPasskeyExists), errors.Is(err, fs.ErrExist), errors.Is(err, automations.ErrAutomationInboxConflict),
		errors.Is(err, device.ErrAliasExists):
		code = connect.CodeAlreadyExists
	case ent.IsNotFound(err), errors.Is(err, fs.ErrNotExist):
		code = connect.CodeNotFound
	case errors.Is(err, host.ErrInvalid), errors.Is(err, auth.ErrDisplayName), errors.Is(err, relay.ErrRoute), errors.Is(err, relay.ErrPrice), errors.Is(err, relay.ErrModel), errors.Is(err, relay.ErrCodexCallbackInvalid), errors.Is(err, device.ErrInvalid), errors.Is(err, host.ErrNotOrdinary), errors.Is(err, fs.ErrInvalid),
		errors.Is(err, auth.ErrSecurityPassword), errors.Is(err, auth.ErrPasskeyName), errors.Is(err, auth.ErrPasskeyResponse),
		errors.Is(err, auth.ErrMFACode),
		errors.Is(err, auth.ErrEmailChangeCode), errors.Is(err, auth.ErrEmailChangeAddress), errors.Is(err, auth.ErrOIDCOrigin):
		code = connect.CodeInvalidArgument
	case errors.Is(err, chats.ErrQueueChanged), errors.Is(err, knowledge.ErrConflict), errors.Is(err, device.ErrDeviceChanged):
		code = connect.CodeAborted
	case errors.Is(err, blob.ErrDirectoryNotEmpty), errors.Is(err, blob.ErrProjectFolderRequired), errors.Is(err, blob.ErrProjectFolderInUse),
		errors.Is(err, chats.ErrQueuePaused), errors.Is(err, host.ErrLocked), errors.Is(err, inspection.ErrContextChanged),
		errors.Is(err, chats.ErrTemporaryConversation), errors.Is(err, automations.ErrAutomationPaused),
		errors.Is(err, device.ErrKeyInUse), errors.Is(err, device.ErrDeviceInUse), errors.Is(err, device.ErrSSHDisabled),
		errors.Is(err, device.ErrKeyRequired), errors.Is(err, device.ErrJumpUnavailable),
		errors.Is(err, automations.ErrAutomationRunRequiresCron), errors.Is(err, automations.ErrAutomationInboxTokenUnreadable),
		errors.Is(err, auth.ErrUnsettledPayments), errors.Is(err, channel.ErrBotNotConfigured),
		errors.Is(err, auth.ErrSecurityVerification), errors.Is(err, auth.ErrPasswordEmailRequired), errors.Is(err, auth.ErrLastLoginMethod), errors.Is(err, auth.ErrPasskeysUnavailable),
		errors.Is(err, auth.ErrMFAChallenge), errors.Is(err, auth.ErrMFAReauthRequired), errors.Is(err, auth.ErrAuthenticatorEnabled), errors.Is(err, auth.ErrAuthenticatorMissing),
		errors.Is(err, auth.ErrPasskeyChallenge), errors.Is(err, auth.ErrEmailChangeUnavailable), errors.Is(err, auth.ErrOIDCProvider):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, blob.ErrQuota), errors.Is(err, auth.ErrEmailChangeCooldown),
		errors.Is(err, auth.ErrMFAAttempts),
		errors.Is(err, auth.ErrPasskeyLimit), errors.Is(err, auth.ErrPasskeyBusy), errors.Is(err, auth.ErrOIDCLimit):
		code = connect.CodeResourceExhausted
	case errors.Is(err, auth.ErrEmailChangeDelivery), errors.Is(err, auth.ErrOIDCUnavailable), errors.Is(err, authzen.ErrUnavailable), errors.Is(err, relay.ErrCodexLoginFailed):
		code = connect.CodeUnavailable
	case errors.Is(err, relay.ErrCodexLoginExpired), errors.Is(err, relay.ErrCodexReauthRequired),
		errors.Is(err, relay.ErrUpstreamUnavailable), errors.Is(err, relay.ErrRevision), errors.Is(err, auth.ErrBusy), errors.Is(err, auth.ErrProtected), errors.Is(err, auth.ErrInactive), errors.Is(err, host.ErrArchived), errors.Is(err, host.ErrBusy), errors.Is(err, host.ErrConfirmation), errors.Is(err, host.ErrStalePlan), errors.Is(err, chats.ErrStaleRetry), errors.Is(err, chats.ErrStaleContinue):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, fs.ErrPermission):
		code = connect.CodePermissionDenied
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		if s.Log != nil {
			s.Log.ErrorContext(ctx, "request failed", "error_type", errorType(err))
		}
		return connect.NewError(connect.CodeInternal, rpcErrorMessage{message: "Internal server error"})
	}
	return connectError(code, err)
}

func asAccount(value *ent.Account) *v1.Account {
	if value == nil {
		return nil
	}
	return &v1.Account{Id: value.ID, Email: value.Email, NostrPubkey: value.NostrPubkey,
		DisplayName: value.DisplayName, EffectiveDisplayName: store.EffectiveDisplayName(value),
		Admin: value.Admin, DetailsLive: value.DetailsLive, Disabled: value.Disabled, CreatedAt: value.CreatedAt}
}

func asConversation(value *ent.Conversation) *v1.Conversation {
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
	return &v1.KnowledgeReference{PageId: ref.PageID}
}

func asMessage(value *ent.Message) *v1.ChatMessage {
	message := &v1.ChatMessage{Id: value.Key, TurnId: value.TurnID, Role: value.Role, Text: chatlog.VisibleMessageText(value), ReplyTo: chatlog.VisibleReplyTo(value), CreatedAt: value.CreatedAt, Sequence: value.ID, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState, QuestionReplies: asQuestionReplies(value.QuestionReplies), QuestionQuote: value.QuestionQuote}
	message.SendKey = sendMessageKey(value.Key, value.SendKey)
	message.ComposerContent = asComposerContent(value.ComposerContent)
	if file, err := chatlog.MessageFile(value); err == nil && file != nil {
		message.Attachment = asFileAttachment(file)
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
			failure, detail := storedError(event.Error)
			message.Callback = &v1.DelegationCallback{DispatchId: event.DispatchID, ConversationId: event.ConversationID, Title: event.Title, TurnId: event.TurnID, MessageId: event.MessageID, Status: event.Status, Read: event.Read, Answer: event.Answer, Error: failure, ErrorDetail: detail, QuestionSequence: event.QuestionSequence, QuestionsJson: string(event.Questions)}
			for _, file := range event.Attachments {
				message.Callback.Attachments = append(message.Callback.Attachments, asFileAttachment(&file))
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

func asFileAttachment(file *chatlog.MessageAttachment) *v1.FileAttachment {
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
		result = append(result, &v1.KnowledgeReference{PageId: ref.PageID})
	}
	return result
}

func asEvent(value *ent.Event) *v1.Event {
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

func response[T any](msg *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) Register(ctx context.Context, req *connect.Request[v1.RegisterRequest]) (*connect.Response[v1.RegisterResponse], error) {
	account, err := s.Auth.RegisterWithTimezone(ctx, req.Msg.Email, req.Msg.Password, req.Msg.Timezone)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	token, err := s.Auth.Issue(ctx, account.ID, client)
	return response(&v1.RegisterResponse{Token: token, Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) Login(ctx context.Context, req *connect.Request[v1.LoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	account, err := s.Auth.Login(ctx, req.Msg.Email, req.Msg.Password)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	result, err := s.Auth.IssuePasswordSession(ctx, account, client)
	return securityResponse(loginResponse(account, result), s.rpcError(ctx, err))
}

func (s *Server) Logout(ctx context.Context, req *connect.Request[v1.LogoutRequest]) (*connect.Response[v1.LogoutResponse], error) {
	return response(&v1.LogoutResponse{}, s.rpcError(ctx, s.Auth.Revoke(ctx, req.Header().Get("Authorization"))))
}

func (s *Server) GetAccount(ctx context.Context, req *connect.Request[v1.GetAccountRequest]) (*connect.Response[v1.GetAccountResponse], error) {
	account, err := s.liveAccount(ctx, req.Header())
	return response(&v1.GetAccountResponse{Account: asAccount(account)}, err)
}

func (s *Server) GetHomeGreetings(ctx context.Context, req *connect.Request[v1.GetHomeGreetingsRequest]) (*connect.Response[v1.GetHomeGreetingsResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.GetHomeGreetingsResponse, error) {
		greetings, err := s.Blobs.ReadHomeGreetings(ctx, accountID)
		return &v1.GetHomeGreetingsResponse{
			Greetings: greetings, UsesDefaults: blob.UsesDefaultHomeGreetings(greetings),
		}, err
	})
}

func (s *Server) UpdateAccount(ctx context.Context, req *connect.Request[v1.UpdateAccountRequest]) (*connect.Response[v1.UpdateAccountResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.UpdateAccountResponse, error) {
		updated, err := s.Auth.DB.Account.UpdateOneID(accountID).SetDetailsLive(req.Msg.DetailsLive).Save(ctx)
		return &v1.UpdateAccountResponse{Account: asAccount(updated)}, err
	})
}

func (s *Server) ListConversations(ctx context.Context, req *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.ListConversationsResponse, error) {
		items, err := listedConversations(ctx, s.Auth.DB.Client, accountID)
		msg := &v1.ListConversationsResponse{}
		msg.Conversations = appendMapped(msg.Conversations, items, asConversation)
		return msg, err
	})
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
	value, err := s.Agents.Conversations.CreateConversationWithFallback(ctx, account.ID, req.Msg.Title, req.Msg.FallbackTitle,
		req.Msg.Clara, req.Msg.ProjectId, req.Msg.RequestId, req.Msg.Temporary, meta, chats.ConversationCreationOptions{
			PlanMode: req.Msg.PlanMode, TemporaryPersonalization: req.Msg.TemporaryPersonalization,
		})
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
	value, err := s.Agents.Conversations.Update(ctx, account.ID, msg.Id, msg.Title, msg.Archived, msg.HideDetails, false, patch)
	return response(&v1.UpdateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteConversation(ctx context.Context, req *connect.Request[v1.DeleteConversationRequest]) (*connect.Response[v1.DeleteConversationResponse], error) {
	return accountAction[v1.DeleteConversationResponse](ctx, s, req.Header(), func(accountID string) error {
		return s.Agents.Conversations.DeleteConversation(ctx, accountID, req.Msg.Id, req.Msg.DeleteFiles)
	})
}

func asModelSelection(selection *v1.ModelSelection) *composer.ModelSelection {
	if selection == nil {
		return nil
	}
	return &composer.ModelSelection{Alias: selection.Alias, Effort: selection.Effort, RuntimeMode: selection.RuntimeMode}
}

func (s *Server) SendMessage(ctx context.Context, req *connect.Request[v1.SendMessageRequest]) (*connect.Response[v1.SendMessageResponse], error) {
	account, err := s.account(ctx, req.Header())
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
		refs = append(refs, chatlog.KnowledgeReference{PageID: ref.GetPageId()})
	}
	var knowledgeContext *chatlog.KnowledgeReference
	if msg.KnowledgeContext != nil {
		knowledgeContext = &chatlog.KnowledgeReference{PageID: msg.KnowledgeContext.PageId}
	}
	result, err := s.Agents.Conversations.Submit(ctx, account.ID, msg.Id, chats.SubmitInput{
		Text: msg.Text, ReplyTo: msg.ReplyTo, RequestID: msg.RequestId, Paths: msg.AttachmentPaths,
		Selection: asModelSelection(msg.ModelSelection), Mode: msg.Mode, QueueAction: msg.QueueAction, QueueVersion: msg.QueueVersion,
		Draft: msg.Draft, ComposerContent: composerContent(msg.ComposerContent), Skills: skills, WithdrawnMessageID: msg.WithdrawnMessageId,
		KnowledgeReferences: refs, KnowledgeContext: knowledgeContext,
	})
	return response(&v1.SendMessageResponse{TurnId: result.TurnID, MessageId: result.MessageID, Status: result.Status}, s.rpcError(ctx, err))
}

func (s *Server) StopTurn(ctx context.Context, req *connect.Request[v1.StopTurnRequest]) (*connect.Response[v1.StopTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if req.Msg.ContextOperationId != "" {
		err := s.Agents.Context.Stop(ctx, account.ID, req.Msg.Id, req.Msg.ContextOperationId)
		return response(&v1.StopTurnResponse{}, s.rpcError(ctx, err))
	}
	return response(&v1.StopTurnResponse{}, s.rpcError(ctx, s.Agents.Conversations.Stop(ctx, account.ID, req.Msg.Id, false, req.Msg.TurnId)))
}

func (s *Server) GetTimeline(ctx context.Context, req *connect.Request[v1.GetTimelineRequest]) (*connect.Response[v1.GetTimelineResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.GetTimelineResponse, error) {
		msg, err := s.getTimeline(ctx, accountID, req.Msg, nil)
		return msg, err
	})
}

func (s *Server) WatchConversation(ctx context.Context, req *connect.Request[v1.WatchConversationRequest], stream *connect.ServerStream[v1.WatchConversationResponse]) error {
	return s.watchTimeline(ctx, req.Header(), req.Msg.Id, req.Msg.After, func(event *v1.Event) error {
		if req.Msg.AnswerOnly && event != nil && !answerPreview(event) {
			return nil
		}
		return stream.Send(&v1.WatchConversationResponse{Event: event})
	})
}

func (s *Server) watchTimeline(ctx context.Context, headers http.Header, owner string, after int64, send func(*v1.Event) error) error {
	account, err := s.account(ctx, headers)
	if err != nil {
		return err
	}
	if _, err := s.Agents.Conversations.Get(ctx, account.ID, owner); err != nil {
		return s.rpcError(ctx, err)
	}
	cursor := after
	if cursor < 0 {
		return s.rpcError(ctx, host.ErrInvalid)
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
			if err := send(nil); err != nil {
				return err
			}
		}
	}
}

func (s *Server) drainTimelineEvents(ctx context.Context, account, owner string, cursor *int64, send func(*v1.Event) error) error {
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
			return s.rpcError(ctx, err)
		}
		if *cursor < floor {
			return publicConnectError(connect.CodeFailedPrecondition, "timeline_cursor_expired", "The event cursor has expired. Reload the conversation")
		}
		for _, item := range events {
			if item.Kind != msgcontract.FaceExpressionEventKind ||
				(kind == conversation.KindClara && messaging.ActiveFaceExpressionEvent(item.Body, time.Now().UnixMilli())) {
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
				Attachment: asFileAttachment(value.Attachment), SendKey: sendMessageKey(value.ID, value.SendKey), ComposerContent: asComposerContent(value.ComposerContent),
			}
		}
		msg.Hits = append(msg.Hits, hit)
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) ListFiles(ctx context.Context, req *connect.Request[v1.ListFilesRequest]) (*connect.Response[v1.ListFilesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path := cmp.Or(req.Msg.Path, "/")
	list, next, err := s.Blobs.SearchFiles(ctx, account.ID, path, req.Msg.Term, req.Msg.Cursor, int(req.Msg.Limit))
	msg := &v1.ListFilesResponse{NextCursor: next}
	for _, value := range list {
		item := &v1.File{Id: value.ID, Path: value.Path, Directory: value.Mode.IsDir(), Size: value.Size, ModifiedAt: value.Modified.UnixMilli()}
		item.EntryId = value.ID
		msg.Files = append(msg.Files, item)
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) GetDiagnostics(ctx context.Context, req *connect.Request[v1.GetDiagnosticsRequest]) (*connect.Response[v1.GetDiagnosticsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	msg := &v1.GetDiagnosticsResponse{}
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		accounts, err := tx.Account.Query().Count(ctx)
		if err != nil {
			return err
		}
		msg.Accounts = int64(accounts)
		var states []struct {
			State run.State
			Count int64
		}
		err = tx.Run.Query().Where(run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)).
			GroupBy(run.FieldState).Aggregate(ent.Count()).Scan(ctx, &states)
		if err != nil {
			return err
		}
		for _, row := range states {
			switch row.State {
			case run.StateQueued:
				msg.Queued = row.Count
			case run.StateRunning, run.StateStopping:
				msg.Running += row.Count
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
	return accountAction[v1.AnswerQuestionResponse](ctx, s, req.Header(), func(accountID string) error {
		msg := req.Msg
		return s.Agents.Conversations.Answer(ctx, accountID, msg.Id, msg.TurnId, msg.QuestionSequence, msg.Answers, chats.QuestionAnswerOptions{
			SkippedIDs: msg.SkippedQuestionIds,
			Dismiss:    msg.Dismiss,
		})
	})
}

func (s *Server) GetSpeech(ctx context.Context, req *connect.Request[v1.GetSpeechRequest]) (*connect.Response[v1.GetSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	session, err := s.Agents.Speech.SpeechSession(ctx, account.ID)
	if errors.Is(err, tts.ErrNotConfigured) {
		return connect.NewResponse(&v1.GetSpeechResponse{}), nil
	}
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	selected := session.SelectedAlias(account.SpeechVoice)
	return connect.NewResponse(&v1.GetSpeechResponse{
		Voices: session.Aliases(), Selected: selected, CacheRevision: session.CacheRevision(selected),
	}), nil
}

func (s *Server) SetSpeech(ctx context.Context, req *connect.Request[v1.SetSpeechRequest]) (*connect.Response[v1.SetSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	session, err := s.Agents.Speech.SpeechSession(ctx, account.ID)
	if err != nil {
		return nil, s.speechError(ctx, err)
	}
	if _, err := session.Resolve(req.Msg.Voice); err != nil {
		return nil, s.rpcError(ctx, host.ErrInvalid)
	}
	err = s.Auth.DB.Account.UpdateOneID(account.ID).SetSpeechVoice(req.Msg.Voice).Exec(ctx)
	return response(&v1.SetSpeechResponse{}, s.rpcError(ctx, err))
}

func (s *Server) SynthesizeSpeech(ctx context.Context, req *connect.Request[v1.SynthesizeSpeechRequest]) (*connect.Response[v1.SynthesizeSpeechResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path, err := s.Agents.Speech.Synthesize(ctx, account.ID, req.Msg.ConversationId, "", req.Msg.Text)
	return response(&v1.SynthesizeSpeechResponse{Path: path}, s.speechError(ctx, err))
}

func appendMapped[S, T any](dst []T, values []S, convert func(S) T) []T {
	for _, v := range values {
		dst = append(dst, convert(v))
	}
	return dst
}
