package server

import (
	"clara-cloud/internal/db"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/device"
	"clara-cloud/internal/relay"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/secret"
	"connectrpc.com/connect"
)

type Server struct {
	requestExports      exportTickets
	projectInstructions sync.Mutex
	Relay               *relay.Service
	OIDC                *auth.OIDC
	Channels            *channel.Service
	Agents              *agent.Service
	Auth                auth.Service
	Blobs               *blob.Store
	Devices             *device.Service
	Log                 *slog.Logger
}

var _ clarav1connect.CloudServiceHandler = (*Server)(nil)

func (s *Server) account(ctx context.Context, header http.Header) (query.Account, error) {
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
	case errors.Is(err, auth.ErrRegistration), errors.Is(err, secret.ErrUnavailable):
		code = connect.CodePermissionDenied
	case errors.Is(err, auth.ErrEmailInUse), errors.Is(err, fs.ErrExist), errors.Is(err, agent.ErrAutomationInboxConflict):
		code = connect.CodeAlreadyExists
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, fs.ErrNotExist):
		code = connect.CodeNotFound
		err = errors.New("未找到资源")
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, auth.ErrDisplayName), errors.Is(err, relay.ErrRoute), errors.Is(err, relay.ErrModel), errors.Is(err, device.ErrInvalid), errors.Is(err, agent.ErrNotOrdinary), errors.Is(err, fs.ErrInvalid):
		code = connect.CodeInvalidArgument
	case errors.Is(err, agent.ErrQueueChanged):
		code = connect.CodeAborted
	case errors.Is(err, blob.ErrDirectoryNotEmpty), errors.Is(err, agent.ErrQueuePaused), errors.Is(err, agent.ErrLocked), errors.Is(err, agent.ErrContextChanged),
		errors.Is(err, agent.ErrTemporaryConversation), errors.Is(err, agent.ErrAutomationPaused),
		errors.Is(err, agent.ErrAutomationRunRequiresCron), errors.Is(err, agent.ErrAutomationInboxTokenUnreadable):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, agent.ErrTokenQuota), errors.Is(err, blob.ErrQuota):
		code = connect.CodeResourceExhausted
	case errors.Is(err, relay.ErrReferenced), errors.Is(err, relay.ErrUpstreamUnavailable), errors.Is(err, relay.ErrRevision), errors.Is(err, auth.ErrBusy), errors.Is(err, auth.ErrProtected), errors.Is(err, auth.ErrInactive), errors.Is(err, agent.ErrArchived), errors.Is(err, agent.ErrBusy), errors.Is(err, agent.ErrConfirmation), errors.Is(err, agent.ErrStalePlan), errors.Is(err, agent.ErrStaleRetry):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, fs.ErrPermission):
		code = connect.CodePermissionDenied
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		s.Log.ErrorContext(ctx, "request failed", "error_type", errorType(err))
		code = connect.CodeInternal
		err = errors.New("服务内部错误")
	}
	return connect.NewError(code, err)
}

func asAccount(value query.Account) *v1.Account {
	return &v1.Account{Id: value.ID, Email: value.Email, DisplayName: value.DisplayName, Admin: value.Admin != 0, DetailsLive: value.DetailsLive != 0, Disabled: value.Disabled != 0, CreatedAt: value.CreatedAt}
}

func asConversation(value query.Conversation) *v1.Conversation {
	return &v1.Conversation{
		Id: value.ID, Title: value.Title, Clara: value.Kind == "clara", Archived: value.Archived != 0, HideDetails: value.HideDetails != 0,
		UpdatedAt: value.UpdatedAt, PlanMode: value.Kind == "ordinary" && value.PlanMode != 0, Pinned: value.Pinned != 0, Color: value.Color,
		Paused: value.Paused != 0, ModelAlias: value.ModelAlias, ReasoningEffort: value.ReasoningEffort, GroupId: value.GroupID,
		ManualOrder: value.ManualOrder, AvatarPath: value.AvatarPath, Locked: value.Locked != 0, Temporary: value.Temporary != 0,
		BranchSourceId: value.BranchSourceID, BranchSourceTitle: value.BranchSourceTitle, BranchAfterMessageSequence: value.BranchAfterMessageSequence,
	}
}

func asMessage(value query.Message) *v1.ChatMessage {
	var files []agent.MessageAttachment
	_ = json.Unmarshal([]byte(value.Attachments), &files)
	message := &v1.ChatMessage{Id: value.ID, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo, CreatedAt: value.CreatedAt, Sequence: value.Sequence, Disliked: value.Disliked != 0, ChannelId: value.ChannelID, ChannelLabel: value.ChannelLabel, DeliveryState: value.DeliveryState, QuestionQuote: value.QuestionQuote}
	message.Feedback = v1.MessageFeedback(value.Feedback)
	message.FeedbackRevision = value.FeedbackRevision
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
	if value.PlanProposal != 0 {
		if proposal, ok := agent.ParseProposal(value.Body); ok {
			message.Proposal = &v1.ProposedPlan{Markdown: proposal.Markdown, Before: proposal.Before, After: proposal.After}
		}
	}
	for _, file := range files {
		message.Attachments = append(message.Attachments, &v1.FileAttachment{Path: file.Path, Name: file.Name})
	}
	return message
}

func asEvent(value query.Event) *v1.Event {
	event := &v1.Event{Sequence: value.Sequence, TurnId: value.TurnID, Kind: value.Kind, Text: value.Body}
	if value.Kind == "tool.call" || value.Kind == "tool.result" {
		event.Text = ""
		var activity agent.ToolActivity
		if json.Unmarshal([]byte(value.Body), &activity) == nil {
			if value.Kind == "tool.call" {
				activity.Call = value.Sequence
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
	token, err := s.Auth.Issue(ctx, account.ID)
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
	account.DetailsLive = 0
	if req.Msg.DetailsLive {
		account.DetailsLive = 1
	}
	_, err = s.Auth.DB.ExecContext(ctx, "UPDATE accounts SET details_live=? WHERE id=?", account.DetailsLive, account.ID)
	return response(&v1.UpdateAccountResponse{Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) ListConversations(ctx context.Context, req *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	items, err := s.Auth.DB.For(db.Conversations).Q.ListConversations(ctx, account.ID)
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
	if req.Msg.Temporary {
		if req.Msg.Clara || req.Msg.ProjectId != "" {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
		value, err := s.Agents.CreateTemporaryConversation(ctx, account.ID, req.Msg.Title, req.Msg.RequestId)
		return response(&v1.CreateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
	}
	value, err := s.Agents.CreateInProject(ctx, account.ID, req.Msg.Title, req.Msg.Clara, req.Msg.ProjectId, req.Msg.RequestId)
	return response(&v1.CreateConversationResponse{Conversation: asConversation(value)}, s.rpcError(ctx, err))
}

func (s *Server) UpdateConversation(ctx context.Context, req *connect.Request[v1.UpdateConversationRequest]) (*connect.Response[v1.UpdateConversationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	value, err := s.Agents.Update(ctx, account.ID, msg.Id, msg.Title, msg.Archived, msg.HideDetails, false)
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
	result, err := s.Agents.Submit(ctx, account.ID, msg.Id, agent.SubmitInput{Text: msg.Text, ReplyTo: msg.ReplyTo, RequestID: msg.RequestId, Paths: msg.AttachmentPaths, Selection: asModelSelection(msg.ModelSelection), Mode: msg.Mode, QueueAction: msg.QueueAction, QueueVersion: msg.QueueVersion, Draft: msg.Draft, Skills: skills, WithdrawnMessageID: msg.WithdrawnMessageId})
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

func (s *Server) getTimeline(ctx context.Context, account string, req *v1.GetTimelineRequest, reactions *timelineReactions) (*v1.GetTimelineResponse, error) {
	msg := &v1.GetTimelineResponse{}
	id := req.Id
	err := s.Auth.DB.For(db.Conversations).Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		conversation, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: id})
		if err != nil {
			return err
		}
		if reactions != nil && conversation.Kind != "clara" {
			return sql.ErrNoRows
		}
		msg.Title = conversation.Title
		if conversation.Locked == 0 {
			pending, err := q.AgentConversationTitlePending(ctx, conversation.ID)
			if err != nil {
				return err
			}
			msg.TitlePending = pending != 0
		}
		msg.PlanMode = conversation.Kind == "ordinary" && conversation.PlanMode != 0
		queue, err := agent.ReadQueue(ctx, tx, id)
		if err != nil {
			return err
		}
		msg.Queue = asQueue(queue)
		rows, err := q.Timeline(ctx, query.TimelineParams{ConversationID: id, After: req.After, Before: req.Before})
		if err != nil {
			return err
		}
		if reactions != nil {
			if err := reactions.load(ctx, q, id, rows); err != nil {
				return err
			}
		}
		for _, value := range rows {
			message := asMessage(value)
			if message.Callback != nil {
				deleted, err := q.TimelineCallbackTargetDeleted(ctx, query.TimelineCallbackTargetDeletedParams{ID: message.Callback.ConversationId, AccountID: account})
				if err != nil {
					return err
				}
				message.Callback.TargetDeleted = deleted != 0
			}
			msg.Messages = append(msg.Messages, message)
		}
		if len(rows) > 0 {
			older, err := q.TimelineHasOlder(ctx, query.TimelineHasOlderParams{ConversationID: id, Sequence: rows[0].Sequence})
			if err != nil {
				return err
			}
			msg.HasOlder = older != 0
		}
		msg.Cursor, err = q.TimelineCursor(ctx, id)
		if err != nil {
			return err
		}
		if conversation.Kind == "ordinary" {
			msg.BranchAfterMessageSequence = conversation.BranchAfterMessageSequence
			msg.TimelineRevision, err = q.TimelineRevision(ctx, id)
			if err != nil {
				return err
			}
		}
		messageTurns := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.TurnID != "" {
				messageTurns = append(messageTurns, row.TurnID)
			}
		}
		ids, err := json.Marshal(messageTurns)
		if err != nil {
			return err
		}
		var includeActive int64
		if req.Before == 0 {
			includeActive = 1
			if conversation.Kind == "ordinary" {
				msg.RetryTurnId, msg.RetryMessageId, err = agent.RetryTarget(ctx, tx, conversation)
				if err != nil {
					return err
				}
				pending, err := q.AgentPendingQuestions(ctx, id)
				if err != nil {
					return err
				}
				for _, question := range pending {
					msg.PendingQuestions = append(msg.PendingQuestions, asEvent(query.Event{Sequence: question.Sequence, TurnID: question.TurnID, Kind: question.Kind, Body: question.Body}))
				}
			}
		}
		operations := query.TimelineContextOperationsParams{ConversationID: id, FirstMessage: 1, IncludeActive: includeActive}
		if len(rows) > 0 {
			operations.FirstMessage = rows[0].Sequence
			operations.LastMessage = rows[len(rows)-1].Sequence
		}
		if !msg.HasOlder && req.After == 0 {
			operations.IncludeBeginning = 1
		}
		contextOperations, err := q.TimelineContextOperations(ctx, operations)
		if err != nil {
			return err
		}
		for _, operation := range contextOperations {
			msg.ContextOperations = append(msg.ContextOperations, &v1.ContextOperation{
				Id: operation.ID, Sequence: operation.Sequence, Action: operation.Action, State: operation.State,
				TurnId: operation.TurnID, AfterMessageSequence: operation.AfterMessageSequence,
				StartedAt: operation.StartedAt, FinishedAt: operation.FinishedAt,
			})
		}
		turns, err := q.TimelineRuns(ctx, query.TimelineRunsParams{ConversationID: id, MessageTurns: string(ids), IncludeActive: includeActive})
		if err != nil {
			return err
		}
		turnIDs := make([]string, 0, len(turns))
		for _, turn := range turns {
			msg.Turns = append(msg.Turns, &v1.Turn{Id: turn.ID, State: turn.State, Error: turn.Error, RequiresConfirmation: turn.RequiresConfirmation != 0,
				Mode: v1.TurnMode(turn.Mode), StartedAt: turn.StartedAt, FinishedAt: turn.FinishedAt})
			turnIDs = append(turnIDs, turn.ID)
		}
		if conversation.Kind == "ordinary" {
			fileTurnIDs, err := json.Marshal(append(messageTurns, turnIDs...))
			if err != nil {
				return err
			}
			msg.TurnFiles, err = timelineTurnFiles(ctx, q, conversation, rows, string(fileTurnIDs))
			if err != nil {
				return err
			}
		}
		ids, err = json.Marshal(turnIDs)
		if err != nil {
			return err
		}
		process, err := q.TimelineProcessEvents(ctx, query.TimelineProcessEventsParams{ConversationID: id, TurnIds: string(ids)})
		if err != nil {
			return err
		}
		for _, value := range process {
			msg.Process = append(msg.Process, asEvent(query.Event{Sequence: value.Sequence, TurnID: value.TurnID, Kind: value.Kind, Body: value.Body}))
		}
		return nil
	})
	return msg, err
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
	store := s.Auth.DB.For(db.Conversations)
	changes, stop := store.WatchTimeline(owner)
	defer stop()
	revalidate := time.NewTicker(15 * time.Second)
	defer revalidate.Stop()
	if err := s.drainTimelineEvents(ctx, owner, &cursor, send); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changes:
			if err := s.drainTimelineEvents(ctx, owner, &cursor, send); err != nil {
				return err
			}
		case <-revalidate.C:
			if _, err := s.account(ctx, headers); err != nil {
				return err
			}
			if _, err := s.Agents.Get(ctx, account.ID, owner); err != nil {
				return s.rpcError(ctx, err)
			}
			if err := send(nil); err != nil {
				return err
			}
		}
	}
}

// drainTimelineEvents reads durable events for a conversation already authorized by the caller.
func (s *Server) drainTimelineEvents(ctx context.Context, owner string, cursor *int64, send func(*v1.Event) error) error {
	store := s.Auth.DB.For(db.Conversations)
	for {
		var floor int64
		var events []query.Event
		err := store.Transaction(ctx, func(tx *sql.Tx) error {
			q := query.New(tx)
			var err error
			floor, err = q.TimelineStreamFloor(ctx, owner)
			if err == nil && *cursor >= floor {
				events, err = q.Events(ctx, query.EventsParams{ConversationID: owner, Sequence: *cursor})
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
			*cursor = item.Sequence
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
		msg.Files = append(msg.Files, &v1.File{Path: value.Path, Directory: value.Mode.IsDir(), Size: value.Size, ModifiedAt: value.Modified.UnixMilli()})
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
		msg.Devices = append(msg.Devices, &v1.Device{Alias: value.Alias, Address: value.Address, Username: value.Username, Fingerprint: value.Fingerprint, Enabled: value.Enabled != 0, CheckedAt: value.CheckedAt, Connected: value.Connected != 0})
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
	var enabled int64
	if value.Enabled {
		enabled = 1
	}
	err = s.Devices.Put(ctx, query.Device{AccountID: account.ID, Alias: value.Alias, Address: value.Address, Username: value.Username, Fingerprint: value.Fingerprint, Enabled: enabled})
	return response(&v1.PutDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) GetDiagnostics(ctx context.Context, req *connect.Request[v1.GetDiagnosticsRequest]) (*connect.Response[v1.GetDiagnosticsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if account.Admin == 0 {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("需要管理员权限"))
	}
	msg := &v1.GetDiagnosticsResponse{}
	if err := s.Auth.DB.For(db.Accounts).QueryRowContext(ctx, "SELECT count(*) FROM accounts").Scan(&msg.Accounts); err != nil {
		return response(msg, s.rpcError(ctx, err))
	}
	runs, err := s.Auth.DB.For(db.Conversations).Q.DiagnosticActiveRuns(ctx)
	if err != nil {
		return response(msg, s.rpcError(ctx, err))
	}
	msg.Queued, msg.Running = runs.Queued, runs.Running
	err = s.Auth.DB.For(db.Files).QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0) FROM blobs").Scan(&msg.Blobs, &msg.BlobBytes)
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
	_, err = s.Auth.DB.ExecContext(ctx, "UPDATE accounts SET speech_voice=? WHERE id=?", req.Msg.Voice, account.ID)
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
