package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/device"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/secret"
	"clara-cloud/internal/speech"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

var (
	ErrTokenQuota   = errors.New("本月 Agent 模型用量已达上限")
	ErrConfirmation = errors.New("请先核对上次中断的操作，并确认继续")
	ErrInvalid      = errors.New("invalid request")
	ErrArchived     = errors.New("conversation is archived")
	ErrLocked       = errors.New("聊天已锁定，请先解锁")
	ErrBusy         = errors.New("conversation has an active turn")
	ErrNotOrdinary  = errors.New("operation requires an ordinary conversation")
	ErrStalePlan    = errors.New("此计划已无法实施，请确认当前会话中的最新计划")
)

type Service struct {
	Clara                *ResidentRuntime
	AutomationSecrets    *secret.Box
	QuotaTokensPerMonth  int64
	ResolveModel         func(context.Context, string, string, string) (model.LanguageModel, error)
	SelectModel          func(context.Context, *sql.Tx, string, string) (string, error)
	ListModels           func(context.Context) ([]relay.Model, string, error)
	QuotaConcurrentTurns int
	runningConversations map[string]bool
	Speech               *speech.Client
	DB                   *db.Store
	Blobs                *blob.Store
	Devices              *device.Service
	Model                model.LanguageModel
	MaxTurns             int
	Log                  *slog.Logger
	wake                 chan struct{}
	titleWake            chan struct{}
	mu                   sync.Mutex
	active               map[string]context.CancelFunc
	activeAccounts       map[string]string
	workers              sync.WaitGroup
	contextCancels       map[string]context.CancelFunc
	contextWorkers       sync.WaitGroup
	contextClosing       bool
	titleConversation    string
	titleCancel          context.CancelFunc
}

func New(database *db.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{DB: database.For(db.Conversations), Blobs: blobs, Devices: devices, Model: language, MaxTurns: limit, Log: logger,
		wake: make(chan struct{}, 1), active: make(map[string]context.CancelFunc), activeAccounts: make(map[string]string), runningConversations: make(map[string]bool)}
	s.titleWake = make(chan struct{}, 1)
	s.Clara = &ResidentRuntime{service: s, wake: make(chan struct{}, 1)}
	s.contextCancels = make(map[string]context.CancelFunc)
	return s
}

func (s *Service) signal() {
	select {
	case s.Clara.wake <- struct{}{}:
	default:
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	select {
	case s.titleWake <- struct{}{}:
	default:
	}
}

func now() int64 { return time.Now().UnixMilli() }

func (s *Service) Get(ctx context.Context, account, conversation string) (query.Conversation, error) {
	return s.DB.Q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
}

func (s *Service) Create(ctx context.Context, account, title string, clara bool) (query.Conversation, error) {
	return s.CreateInProject(ctx, account, title, clara, "", "")
}

func (s *Service) CreateInProject(ctx context.Context, account, title string, clara bool, project, request string) (query.Conversation, error) {
	return s.createConversation(ctx, account, title, clara, project, request, false, ModelSelection{})
}

func (s *Service) createConversation(ctx context.Context, account, title string, clara bool, project, request string, temporary bool, selection ModelSelection) (query.Conversation, error) {
	if (clara && (project != "" || request != "")) || len(request) > 128 {
		return query.Conversation{}, ErrInvalid
	}
	if selection.Alias == "" && selection.Effort != "" {
		return query.Conversation{}, fmt.Errorf("%w：指定 reasoning_effort 时需要提供 model_alias", ErrInvalid)
	}
	kind, fallback, avatar := "ordinary", "新聊天", ""
	if clara {
		kind, fallback = "clara", "Clara"
		avatar = claraFaceAvatar
	}
	title = strings.TrimSpace(title)
	automaticTitle := !clara && title == ""
	if title == "" {
		title = fallback
	}
	if len([]rune(title)) > 120 {
		return query.Conversation{}, ErrInvalid
	}
	var value query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		if request != "" {
			record, err := q.FindConversationCreateRequest(ctx, query.FindConversationCreateRequestParams{AccountID: account, RequestID: request})
			if err == nil {
				if record.Temporary != flag(temporary) || record.ProjectID != project || (record.Title != "" && record.Title != title) {
					return ErrInvalid
				}
				value, err = q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: record.ConversationID})
				return err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if project != "" {
			if _, err := q.OwnedSidebarGroup(ctx, query.OwnedSidebarGroupParams{ID: project, AccountID: account}); err != nil {
				return err
			}
		}
		if selection.Alias != "" {
			if s.SelectModel == nil {
				return relay.ErrModel
			}
			if _, err := s.SelectModel(ctx, tx, selection.Alias, selection.Effort); err != nil {
				return err
			}
		}
		key := id.New("chat")
		if err := q.InsertAgentConversation(ctx, query.InsertAgentConversationParams{
			ID: key, AccountID: account, Title: title, Kind: kind, UpdatedAt: now(), GroupID: project, Temporary: flag(temporary), AvatarPath: avatar,
		}); err != nil {
			return err
		}
		if selection.Alias != "" {
			if err := q.SetAgentModel(ctx, query.SetAgentModelParams{ID: key, ModelAlias: selection.Alias, ReasoningEffort: selection.Effort}); err != nil {
				return err
			}
		}
		if automaticTitle {
			if err := q.InsertAgentConversationTitleJob(ctx, query.InsertAgentConversationTitleJobParams{
				ConversationID: key, Private: flag(temporary),
			}); err != nil {
				return err
			}
		}
		if clara {
			existing, err := q.AgentResidentConversation(ctx, account)
			if err != nil {
				return err
			}
			key = existing.ID
		}
		if request != "" {
			if err := q.SaveConversationCreateRequest(ctx, query.SaveConversationCreateRequestParams{
				AccountID: account, RequestID: request, ConversationID: key, ProjectID: project, Title: title, Temporary: flag(temporary),
			}); err != nil {
				return err
			}
		}
		var err error
		value, err = q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: key})
		return err
	})
	return value, err
}

func (s *Service) Update(ctx context.Context, account, conversation string, title *string, archived, hide *bool, manager bool) (query.Conversation, error) {
	var value query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		var err error
		value, err = mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		if manager && value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if manager && value.Archived != 0 && (archived == nil || *archived || title != nil) {
			return ErrArchived
		}
		if title != nil {
			value.Title = strings.TrimSpace(*title)
			if value.Title == "" || len([]rune(value.Title)) > 120 {
				return ErrInvalid
			}
			if err := cancelConversationTitleJob(ctx, tx, conversation); err != nil {
				return err
			}
		}
		if archived != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			if value.Temporary != 0 {
				return ErrTemporaryConversation
			}
			if *archived {
				if err := ensureIdle(ctx, tx, conversation); err != nil {
					return err
				}
				if err := cancelDelegations(ctx, tx, conversation, "", "目标对话已归档"); err != nil {
					return err
				}
			}
			value.Archived = flag(*archived)
		}
		if hide != nil {
			if value.Kind != "clara" {
				return ErrInvalid
			}
			value.HideDetails = flag(*hide)
		}
		value.UpdatedAt = now()
		return q.UpdateAgentConversation(ctx, query.UpdateAgentConversationParams{
			Title: value.Title, Archived: value.Archived, HideDetails: value.HideDetails,
			UpdatedAt: value.UpdatedAt, ID: conversation,
		})
	})
	return value, err
}

func setConversationTitleFallback(ctx context.Context, q *query.Queries, conversation, text string, files []MessageAttachment) error {
	line, _, _ := strings.Cut(text, "\n")
	if line == "" && len(files) > 0 {
		line = files[0].Name
	}
	if line == "" {
		return nil
	}
	count, err := q.SetAgentConversationTitleFallback(ctx, conversation)
	if err != nil || count == 0 {
		return err
	}
	chars := []rune(line)
	return q.RenameAgentConversation(ctx, query.RenameAgentConversationParams{
		ID: conversation, Title: string(chars[:min(conversationTitleLimit, len(chars))]),
	})
}

func flag(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func ensureIdle(ctx context.Context, tx *sql.Tx, conversation string) error {
	exists, err := query.New(tx).AgentHasActiveWork(ctx, conversation)
	if err == nil && exists != 0 {
		return ErrBusy
	}
	return err
}

func (s *Service) Delete(ctx context.Context, account, conversation string, manager bool) error {
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		value, err := mutableConversation(ctx, query.New(tx), account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if manager && value.Archived != 0 {
			return ErrArchived
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if err := cancelDelegations(ctx, tx, conversation, "", "目标对话已删除"); err != nil {
			return err
		}
		err = query.New(tx).DeleteAgentConversation(ctx, conversation)
		if err != nil {
			return err
		}
		err = query.New(tx).EmitAgentDeletionEvents(ctx, query.EmitAgentDeletionEventsParams{CreatedAt: now(), ConversationID: conversation})
		return err
	})
	if err == nil {
		s.cancelConversationTitle(conversation)
	}
	return err
}

func (s *Service) Send(ctx context.Context, account, conversation, text, reply, request, role string) (string, error) {
	if role == "automation" || role == "goal" {
		c, err := s.Get(ctx, account, conversation)
		if err != nil {
			return "", err
		}
		if c.Kind == "clara" {
			if role == "goal" {
				return "", ErrNotOrdinary
			}
			return s.Clara.Enqueue(ctx, account, conversation, role, text, request)
		}
		if role == "automation" {
			return "", ErrInvalid
		}
	}
	return s.send(ctx, account, conversation, text, reply, request, role, "", "", nil, nil, false, nil)
}

type ModelSelection struct {
	Alias, Effort string
}

type MessageAttachment struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

func (s *Service) SendChannel(ctx context.Context, account, conversation, text, request, binding, replyKey string, version []byte, files []MessageAttachment) (string, error) {
	return s.send(ctx, account, conversation, text, "", request, "channel", binding, replyKey, version, files, false, nil)
}

func (s *Service) send(ctx context.Context, account, conversation, text, reply, request, role, binding, replyKey string, version []byte, files []MessageAttachment, approve bool, selection *ModelSelection) (string, error) {
	text = strings.TrimSpace(text)
	if (text == "" && len(files) == 0) || len(text) > 65536 || len(request) > 100 {
		return "", ErrInvalid
	}
	if request == "" {
		request = id.New("msg")
	}
	attachments, err := json.Marshal(files)
	if err != nil {
		return "", err
	}
	// A client idempotency key is scoped to this conversation and sender.
	messageID := conversation + ":" + role + ":" + request
	if approve {
		messageID = approvalMessageID(conversation, reply)
	}
	var turn string
	write := s.DB.Transaction
	if len(files) > 0 {
		write = func(ctx context.Context, run func(*sql.Tx) error) error {
			return s.DB.Atomic(ctx, []db.Module{db.Files}, run)
		}
	}
	err = write(ctx, func(tx *sql.Tx) error {
		value, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if role == "clara" && value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Temporary != 0 && role != "user" {
			return ErrTemporaryConversation
		}
		if value.Kind == "clara" {
			if role == "goal" || approve {
				return ErrNotOrdinary
			}
			value.PlanMode = 0
		}
		if value.Archived != 0 && !approve {
			return ErrArchived
		}
		var previous, previousReply, previousAttachments string
		existing, queryErr := query.New(tx).AgentExistingMessage(ctx, messageID)
		err = queryErr
		if err == nil {
			turn, previous, previousReply, previousAttachments = existing.TurnID, existing.Body, existing.ReplyTo, existing.Attachments
		}
		switch {
		case err == nil:
			if previous != text || previousReply != reply || previousAttachments != string(attachments) {
				return ErrInvalid
			}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if value.Locked != 0 {
			return ErrLocked
		}
		_, operationErr := query.New(tx).ActiveManualContextOperation(ctx, conversation)
		deferredChannel := operationErr == nil && binding != "" && value.Kind == "clara"
		if operationErr == nil && !deferredChannel {
			return ErrBusy
		}
		if operationErr != nil && !errors.Is(operationErr, sql.ErrNoRows) {
			return operationErr
		}
		if approve {
			if err := approveLatestPlan(ctx, tx, value, reply); err != nil {
				return err
			}
			value.PlanMode = 0
		}
		blocked, err := query.New(tx).AgentHasUnconfirmedRun(ctx, conversation)
		if err != nil {
			return err
		}
		if blocked != 0 && value.Paused == 0 {
			return ErrConfirmation
		}
		if s.QuotaTokensPerMonth > 0 {
			used, err := monthUsage(ctx, tx, account)
			if err != nil {
				return err
			}
			if used >= s.QuotaTokensPerMonth {
				return ErrTokenQuota
			}
		}
		if reply != "" {
			if _, err := query.New(tx).AgentReplyExists(ctx, query.AgentReplyExistsParams{ConversationID: conversation, ID: reply}); err != nil {
				return err
			}
		}
		alias := value.ModelAlias
		if selection != nil {
			alias = selection.Alias
			if s.SelectModel != nil {
				alias, err = s.SelectModel(ctx, tx, alias, selection.Effort)
				if err != nil {
					return err
				}
			}
			if value.ModelAlias != selection.Alias || value.ReasoningEffort != selection.Effort {
				if err := query.New(tx).SetAgentModel(ctx, query.SetAgentModelParams{ModelAlias: selection.Alias, ReasoningEffort: selection.Effort, ID: conversation}); err != nil {
					return err
				}
			}
			value.ReasoningEffort = selection.Effort
		}
		if !deferredChannel {
			turn, err = query.New(tx).AgentActiveRun(ctx, conversation)
		}
		if !deferredChannel && errors.Is(err, sql.ErrNoRows) {
			if s.QuotaConcurrentTurns > 0 {
				active, err := query.New(tx).AgentActiveRunCount(ctx, account)
				if err != nil {
					return err
				}
				if active >= int64(s.QuotaConcurrentTurns) {
					return ErrBusy
				}
			}
			if selection == nil && s.SelectModel != nil {
				var selectionErr error
				alias, selectionErr = s.SelectModel(ctx, tx, alias, value.ReasoningEffort)
				if value.ReasoningEffort != "" && errors.Is(selectionErr, relay.ErrModel) {
					alias, selectionErr = s.SelectModel(ctx, tx, value.ModelAlias, "")
					if selectionErr == nil {
						value.ReasoningEffort = ""
						if err := query.New(tx).ClearAgentReasoningEffort(ctx, conversation); err != nil {
							return err
						}
					}
				}
				if selectionErr != nil {
					return selectionErr
				}
			}
			turn = id.New("turn")
			if err := query.New(tx).InsertQueuedAgentRun(ctx, query.InsertQueuedAgentRunParams{
				RunID: turn, ConversationID: conversation, StartedAt: now(),
				ModelAlias: alias, ReasoningEffort: value.ReasoningEffort, PlanMode: sql.NullInt64{Int64: value.PlanMode, Valid: true},
			}); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		for _, file := range files {
			var digest sql.NullString
			fileDigest, err := query.New(tx).AgentAttachmentDigest(ctx, query.AgentAttachmentDigestParams{AccountID: account, Path: file.Path})
			if err == nil {
				digest = fileDigest
			}
			if err != nil {
				return err
			}
			if !digest.Valid {
				return ErrInvalid
			}
		}
		createdAt := now()
		if err := query.New(tx).InsertAgentIncomingMessage(ctx, query.InsertAgentIncomingMessageParams{
			ID: messageID, ConversationID: conversation, TurnID: turn,
			Role: role, Body: text, ReplyTo: reply,
			Attachments: string(attachments), CreatedAt: createdAt,
		}); err != nil {
			return err
		}
		if deferredChannel {
			err = query.New(tx).InsertDeferredResidentChannelInput(ctx, query.InsertDeferredResidentChannelInputParams{
				MessageID: messageID, ConversationID: conversation, CreatedAt: createdAt,
			})
		} else {
			err = query.New(tx).InsertAgentRunInput(ctx, query.InsertAgentRunInputParams{TurnID: turn, MessageID: messageID})
		}
		if err != nil {
			return err
		}
		if role == "goal" {
			key, previousTurns, ok := strings.Cut(request, ":")
			if !ok {
				return ErrInvalid
			}
			used, err := strconv.ParseInt(previousTurns, 10, 64)
			if err != nil {
				return ErrBusy
			}
			count, err := query.New(tx).AdvanceAgentGoalRun(ctx, query.AdvanceAgentGoalRunParams{RunID: turn, GoalID: key, ConversationID: conversation, ExpectedTurns: used})
			if err != nil {
				return err
			}
			if count == 0 {
				return ErrBusy
			}
		}
		if binding != "" {
			if _, err := query.New(tx).AgentInboundBindingAuthorized(ctx, query.AgentInboundBindingAuthorizedParams{ID: binding, AccountID: account, Credential: version}); err != nil {
				return err
			}
			if err := query.New(tx).SetAgentIncomingMessageChannel(ctx, query.SetAgentIncomingMessageChannelParams{BindingID: binding, MessageID: messageID}); err != nil {
				return err
			}
			if err := query.New(tx).InsertAgentChannelInput(ctx, query.InsertAgentChannelInputParams{MessageID: messageID, BindingID: binding, ReplyKey: replyKey}); err != nil {
				return err
			}
		}
		q := query.New(tx)
		if err := setConversationTitleFallback(ctx, q, conversation, text, files); err != nil {
			return err
		}
		if err := q.TouchAgentConversation(ctx, query.TouchAgentConversationParams{UpdatedAt: now(), ID: conversation}); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, turn, "message", "")
	})
	if err == nil {
		s.Log.DebugContext(logging.WithRunID(ctx, turn), "agent message accepted", "conversation_id", conversation)
		s.signal()
	}
	return turn, err
}

func (s *Service) Stop(ctx context.Context, account, conversation string, manager bool, expected ...string) error {
	var turn string
	status := "stopped"
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		c, err := mutableConversation(ctx, query.New(tx), account, conversation)
		if err != nil {
			return err
		}
		if manager && c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if c.Archived != 0 {
			return ErrArchived
		}
		activeRun, err := query.New(tx).AgentActiveRunDetails(ctx, conversation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		turn = activeRun.ID
		if len(expected) > 0 && expected[0] != "" && expected[0] != turn {
			turn = ""
			return nil
		}
		if err := query.New(tx).PauseAgentQueue(ctx, conversation); err != nil {
			return err
		}
		j := job{turn: turn, conversation: conversation, kind: c.Kind}
		if activeRun.State == "queued" {
			if err := query.New(tx).StopAgentRun(ctx, query.StopAgentRunParams{FinishedAt: now(), ID: turn}); err != nil {
				return err
			}
			if err := finishDelegations(ctx, tx, turn, "stopped", "", ""); err != nil {
				return err
			}
			if err := releaseInputs(ctx, tx, j); err != nil {
				return err
			}
			return insertEvent(ctx, tx, conversation, turn, "state", "stopped")
		}
		state, err := readRunCheckpoint(ctx, query.New(tx), conversation, activeRun.Checkpoint)
		if err != nil {
			return err
		}
		if err := recoverDeliveries(ctx, tx, turn, state); err != nil {
			return err
		}
		detail := ""
		if state.recoverPending() {
			status, detail = "interrupted", "有操作结果未知。请核对状态后确认继续。"
		}
		return finishTurn(ctx, tx, j, state, status, detail)
	})
	if err == nil && turn != "" {
		s.mu.Lock()
		if cancel := s.active[turn]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
		s.Log.DebugContext(logging.WithRunID(ctx, turn), "agent run finished", "conversation_id", conversation, "status", status)
	}
	return err
}

func insertEvent(ctx context.Context, connection query.DBTX, conversation, turn, kind, body string) error {
	return query.New(connection).InsertAgentEvent(ctx, query.InsertAgentEventParams{ConversationID: conversation, TurnID: turn, Kind: kind, Body: body, CreatedAt: now()})
}

func (s *Service) Emit(ctx context.Context, conversation, turn, kind, body string) error {
	return insertEvent(ctx, s.DB, conversation, turn, kind, body)
}

func (s *Service) emitRunning(ctx context.Context, j job, kind, body string) error {
	return s.DB.Q.InsertRunningAgentEvent(ctx, query.InsertRunningAgentEventParams{
		ConversationID: j.conversation, TurnID: j.turn, Kind: kind, Body: body, CreatedAt: now(),
	})
}

func (s *Service) Run(ctx context.Context) {
	defer s.closeContextWork()
	titlesDone := make(chan struct{})
	go func() {
		defer close(titlesDone)
		s.runConversationTitles(ctx)
	}()
	defer func() { <-titlesDone }()
	done := make(chan struct{})
	go func() { defer close(done); s.Clara.Run(ctx) }()
	defer func() { <-done }()
	defer s.workers.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.dispatch(ctx); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "agent dispatch failed", "kind", "ordinary", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) dispatch(ctx context.Context) error {
	if err := s.promoteQueues(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	available := s.MaxTurns - len(s.active)
	s.mu.Unlock()
	if available < 1 {
		return nil
	}
	rows, err := s.DB.Q.AgentRunnableOrdinaryRuns(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		j := job{
			turn: row.RunID, conversation: row.ConversationID, account: row.AccountID,
			title: row.Title, kind: row.Kind, cwd: row.Cwd, plan: row.PlanMode != 0,
			modelAlias: row.ModelAlias, effort: row.ReasoningEffort,
		}
		if available == 0 {
			break
		}
		run, cancel, ok := s.acquire(ctx, j)
		if !ok {
			continue
		}
		available--
		s.workers.Go(func() {
			defer s.release(j, cancel)
			if err := s.run(run, j); err != nil && run.Err() == nil {
				s.Log.ErrorContext(logging.WithRunID(run, j.turn), "agent run failed", "conversation_id", j.conversation,
					"kind", j.kind, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	return nil
}

func (s *Service) languageModel(ctx context.Context, account, alias, effort string) (model.LanguageModel, error) {
	if s.ResolveModel != nil {
		return s.ResolveModel(ctx, account, alias, effort)
	}
	return s.Model, nil
}

func (s *Service) ConfirmInterrupted(ctx context.Context, account, conversation, turn string) error {
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		var updated int64
		if value.Kind == "ordinary" {
			updated, err = q.AcknowledgeOrdinaryInterruption(ctx, query.AcknowledgeOrdinaryInterruptionParams{
				RunID: turn, ConversationID: conversation, AccountID: account,
			})
		} else {
			updated, err = q.AcknowledgeResidentInterruption(ctx, query.AcknowledgeResidentInterruptionParams{
				RunID: turn, ConversationID: conversation, AccountID: account,
			})
		}
		if err != nil {
			return err
		}
		if updated == 0 {
			return sql.ErrNoRows
		}
		return insertEvent(ctx, tx, conversation, turn, "state", "interrupted")
	})
	if err == nil {
		s.signal()
	}
	return err
}
