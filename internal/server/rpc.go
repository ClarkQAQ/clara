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
	requestExports exportTickets
	Relay          *relay.Service
	OIDC           *auth.OIDC
	Channels       *channel.Service
	Agents         *agent.Service
	Auth           auth.Service
	Blobs          *blob.Store
	Devices        *device.Service
	Log            *slog.Logger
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
	case errors.Is(err, auth.ErrEmailInUse), errors.Is(err, fs.ErrExist):
		code = connect.CodeAlreadyExists
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, fs.ErrNotExist):
		code = connect.CodeNotFound
		err = errors.New("未找到资源")
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, auth.ErrDisplayName), errors.Is(err, relay.ErrRoute), errors.Is(err, relay.ErrModel), errors.Is(err, device.ErrInvalid), errors.Is(err, agent.ErrNotOrdinary), errors.Is(err, fs.ErrInvalid):
		code = connect.CodeInvalidArgument
	case errors.Is(err, agent.ErrTokenQuota):
		code = connect.CodeResourceExhausted
	case errors.Is(err, relay.ErrReferenced), errors.Is(err, relay.ErrUpstreamUnavailable), errors.Is(err, relay.ErrRevision), errors.Is(err, auth.ErrBusy), errors.Is(err, auth.ErrProtected), errors.Is(err, auth.ErrInactive), errors.Is(err, agent.ErrArchived), errors.Is(err, agent.ErrBusy), errors.Is(err, agent.ErrConfirmation), errors.Is(err, agent.ErrStalePlan):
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
	return &v1.Conversation{Id: value.ID, Title: value.Title, Clara: value.Kind == "clara", Archived: value.Archived != 0, HideDetails: value.HideDetails != 0, UpdatedAt: value.UpdatedAt, PlanMode: value.PlanMode != 0, Pinned: value.Pinned != 0, Color: value.Color, Paused: value.Paused != 0, ModelAlias: value.ModelAlias, ReasoningEffort: value.ReasoningEffort}
}

func asMessage(value query.Message) *v1.ChatMessage {
	var files []agent.MessageAttachment
	_ = json.Unmarshal([]byte(value.Attachments), &files)
	message := &v1.ChatMessage{Id: value.ID, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo, CreatedAt: value.CreatedAt, Sequence: value.Sequence, Disliked: value.Disliked != 0}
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
	value, err := s.Agents.Create(ctx, account.ID, req.Msg.Title, req.Msg.Clara)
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
	turn, err := s.Agents.SendWithAttachments(ctx, account.ID, msg.Id, msg.Text, msg.ReplyTo, msg.RequestId, msg.AttachmentPaths, asModelSelection(msg.ModelSelection))
	return response(&v1.SendMessageResponse{TurnId: turn}, s.rpcError(ctx, err))
}

func (s *Server) StopTurn(ctx context.Context, req *connect.Request[v1.StopTurnRequest]) (*connect.Response[v1.StopTurnResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.StopTurnResponse{}, s.rpcError(ctx, s.Agents.Stop(ctx, account.ID, req.Msg.Id, false)))
}

func (s *Server) GetTimeline(ctx context.Context, req *connect.Request[v1.GetTimelineRequest]) (*connect.Response[v1.GetTimelineResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := &v1.GetTimelineResponse{}
	err = s.Auth.DB.For(db.Conversations).Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		conversation, err := q.Conversation(ctx, query.ConversationParams{AccountID: account.ID, ID: req.Msg.Id})
		if err != nil {
			return err
		}
		msg.PlanMode = conversation.PlanMode != 0
		id := req.Msg.Id
		rows, err := q.Timeline(ctx, query.TimelineParams{ConversationID: id, After: req.Msg.After, Before: req.Msg.Before})
		if err != nil {
			return err
		}
		for _, value := range rows {
			msg.Messages = append(msg.Messages, asMessage(value))
		}
		if len(rows) > 0 {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE conversation_id=? AND sequence<?)", id, rows[0].Sequence).Scan(&msg.HasOlder); err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(sequence),0) FROM events WHERE conversation_id=?", id).Scan(&msg.Cursor); err != nil {
			return err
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
		turns, err := tx.QueryContext(ctx, `SELECT t.id,t.state,t.error,(t.state='interrupted' AND t.acknowledged=0),
		coalesce(t.plan_mode+1,0),coalesce((SELECT min(e.created_at) FROM events e WHERE e.turn_id=t.id AND e.kind='state' AND e.body='running'),0),t.finished_at
		FROM turns t WHERE t.conversation_id=? AND (t.id IN (SELECT value FROM json_each(?))
		OR (? AND (t.state IN ('queued','running') OR (t.state='interrupted' AND t.acknowledged=0))))
		ORDER BY t.started_at DESC,t.rowid DESC`, id, string(ids), req.Msg.Before == 0)
		if err != nil {
			return err
		}
		for turns.Next() {
			value := &v1.Turn{}
			if err := turns.Scan(&value.Id, &value.State, &value.Error, &value.RequiresConfirmation, &value.Mode, &value.StartedAt, &value.FinishedAt); err != nil {
				turns.Close()
				return err
			}
			msg.Turns = append(msg.Turns, value)
		}
		if err := errors.Join(turns.Err(), turns.Close()); err != nil {
			return err
		}
		turnIDs := make([]string, 0, len(msg.Turns))
		for _, turn := range msg.Turns {
			turnIDs = append(turnIDs, turn.Id)
		}
		ids, err = json.Marshal(turnIDs)
		if err != nil {
			return err
		}
		process, err := tx.QueryContext(ctx, `SELECT e.sequence,e.turn_id,e.kind,e.body FROM events e JOIN turns t ON t.id=e.turn_id
		WHERE e.conversation_id=? AND e.turn_id IN (SELECT value FROM json_each(?)) AND
		(e.kind IN ('tool','tool.call','tool.result','resume','question','question.answered','step','step.text','progress','task','plan','channel.interrupted','channel.retry')
		OR (e.kind='text.delta' AND t.state IN ('queued','running') AND e.sequence>coalesce(
		(SELECT max(sequence) FROM events WHERE turn_id=t.id AND kind IN ('step','progress','resume')),0)))
		ORDER BY e.sequence`, id, string(ids))
		if err != nil {
			return err
		}
		defer process.Close()
		for process.Next() {
			var value query.Event
			if err := process.Scan(&value.Sequence, &value.TurnID, &value.Kind, &value.Body); err != nil {
				return err
			}
			msg.Process = append(msg.Process, asEvent(value))
		}
		return process.Err()
	})
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) WatchConversation(ctx context.Context, req *connect.Request[v1.WatchConversationRequest], stream *connect.ServerStream[v1.WatchConversationResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	if _, err := s.Agents.Get(ctx, account.ID, req.Msg.Id); err != nil {
		return s.rpcError(ctx, err)
	}
	cursor := req.Msg.After
	if cursor < 0 {
		return s.rpcError(ctx, agent.ErrInvalid)
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	revalidate := time.NewTicker(15 * time.Second)
	defer revalidate.Stop()
	for {
		var floor int64
		if err := s.Auth.DB.For(db.Conversations).QueryRowContext(ctx, "SELECT stream_floor FROM conversations WHERE id=?", req.Msg.Id).Scan(&floor); err != nil {
			return s.rpcError(ctx, err)
		}
		if cursor < floor {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("事件游标已过期，请重新读取会话"))
		}
		events, err := s.Auth.DB.For(db.Conversations).Q.Events(ctx, query.EventsParams{ConversationID: req.Msg.Id, Sequence: cursor})
		if err != nil {
			return s.rpcError(ctx, err)
		}
		for _, item := range events {
			if err := stream.Send(&v1.WatchConversationResponse{Event: asEvent(item)}); err != nil {
				return err
			}
			cursor = item.Sequence
		}
		if len(events) == 128 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		case <-revalidate.C:
			if _, err := s.account(ctx, req.Header()); err != nil {
				return err
			}
			if _, err := s.Agents.Get(ctx, account.ID, req.Msg.Id); err != nil {
				return s.rpcError(ctx, err)
			}
			if err := stream.Send(&v1.WatchConversationResponse{}); err != nil {
				return err
			}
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
			Id: value.ID, Sequence: value.Sequence, TurnId: value.TurnID, Role: value.Role, Text: value.Body, ReplyTo: value.ReplyTo, CreatedAt: value.CreatedAt,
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
	for _, read := range []struct {
		module    db.Module
		statement string
		values    []any
	}{
		{db.Accounts, "SELECT count(*) FROM accounts", []any{&msg.Accounts}},
		{db.Conversations, "SELECT coalesce(sum(state='queued'),0),coalesce(sum(state='running'),0) FROM turns WHERE state IN ('queued','running')", []any{&msg.Queued, &msg.Running}},
		{db.Files, "SELECT count(*),coalesce(sum(size),0) FROM blobs", []any{&msg.Blobs, &msg.BlobBytes}},
	} {
		if err = s.Auth.DB.For(read.module).QueryRowContext(ctx, read.statement).Scan(read.values...); err != nil {
			break
		}
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) AnswerQuestion(ctx context.Context, req *connect.Request[v1.AnswerQuestionRequest]) (*connect.Response[v1.AnswerQuestionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	err = s.Agents.Answer(ctx, account.ID, msg.Id, msg.TurnId, msg.QuestionSequence, msg.Answers)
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
