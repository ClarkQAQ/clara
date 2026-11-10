package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/device"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/speech"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

var (
	ErrTokenQuota   = errors.New("本月 Agent 模型用量已达上限")
	ErrConfirmation = errors.New("请先核对上次中断的操作，并确认继续")
	ErrInvalid      = errors.New("invalid request")
	ErrArchived     = errors.New("conversation is archived")
	ErrBusy         = errors.New("conversation has an active turn")
	ErrNotOrdinary  = errors.New("operation requires an ordinary conversation")
	ErrStalePlan    = errors.New("此计划已无法实施，请确认当前会话中的最新计划")
)

type Service struct {
	QuotaTokensPerMonth  int64
	ResolveModel         func(context.Context, string, string, string) (model.LanguageModel, error)
	SelectModel          func(context.Context, *sql.Tx, string, string) (string, error)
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
	mu                   sync.Mutex
	active               map[string]context.CancelFunc
	workers              sync.WaitGroup
}

func New(database *db.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	return &Service{DB: database.For(db.Conversations), Blobs: blobs, Devices: devices, Model: language, MaxTurns: limit, Log: logger,
		wake: make(chan struct{}, 1), active: make(map[string]context.CancelFunc), runningConversations: make(map[string]bool)}
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func now() int64 { return time.Now().UnixMilli() }

func (s *Service) Get(ctx context.Context, account, conversation string) (query.Conversation, error) {
	return s.DB.Q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
}

func (s *Service) Create(ctx context.Context, account, title string, clara bool) (query.Conversation, error) {
	kind, fallback := "ordinary", "新聊天"
	if clara {
		kind, fallback = "clara", "Clara"
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = fallback
	}
	if len([]rune(title)) > 120 {
		return query.Conversation{}, ErrInvalid
	}
	value := query.Conversation{ID: id.New("chat"), AccountID: account, Title: title, Kind: kind, HideDetails: 1, Color: "blue", Cwd: "local:///", UpdatedAt: now()}
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO conversations(id,account_id,title,kind,updated_at)
		VALUES(?,?,?,?,?) ON CONFLICT(account_id) WHERE kind='clara' DO NOTHING`, value.ID, account, title, kind, value.UpdatedAt)
		if err != nil || !clara {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id,title,hide_details,cwd,updated_at,color,paused,model_alias,reasoning_effort FROM conversations
		WHERE account_id=? AND kind='clara'`, account).Scan(&value.ID, &value.Title, &value.HideDetails, &value.Cwd, &value.UpdatedAt, &value.Color, &value.Paused, &value.ModelAlias, &value.ReasoningEffort)
	})
	return value, err
}

func (s *Service) Update(ctx context.Context, account, conversation string, title *string, archived, hide *bool, manager bool) (query.Conversation, error) {
	var value query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var err error
		value, err = query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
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
		}
		if archived != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			if *archived {
				if err := ensureIdle(ctx, tx, conversation); err != nil {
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
		_, err = tx.ExecContext(ctx, "UPDATE conversations SET title=?,archived=?,hide_details=?,updated_at=? WHERE id=?",
			value.Title, value.Archived, value.HideDetails, value.UpdatedAt, conversation)
		return err
	})
	return value, err
}

func flag(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func ensureIdle(ctx context.Context, tx *sql.Tx, conversation string) error {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM turns WHERE conversation_id=? AND state IN ('queued','running'))`, conversation).Scan(&exists)
	if err == nil && exists != 0 {
		return ErrBusy
	}
	return err
}

func (s *Service) Delete(ctx context.Context, account, conversation string, manager bool) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		value, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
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
		_, err = tx.ExecContext(ctx, "DELETE FROM conversations WHERE id=?", conversation)
		return err
	})
}

func (s *Service) Send(ctx context.Context, account, conversation, text, reply, request, role string) (string, error) {
	return s.send(ctx, account, conversation, text, reply, request, role, "", "", nil, nil, false, nil)
}

type ModelSelection struct {
	Alias, Effort string
}

func (s *Service) SendWithAttachments(ctx context.Context, account, conversation, text, reply, request string, paths []string, selection *ModelSelection) (string, error) {
	if len(paths) > 10 {
		return "", ErrInvalid
	}
	files := make([]MessageAttachment, 0, len(paths))
	for _, name := range paths {
		clean, err := blob.Clean(name)
		if err != nil || clean == "/" {
			return "", ErrInvalid
		}
		files = append(files, MessageAttachment{Path: clean, Name: path.Base(clean)})
	}
	return s.send(ctx, account, conversation, text, reply, request, "user", "", "", nil, files, false, selection)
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
		if value.Archived != 0 && !approve {
			return ErrArchived
		}
		var previous, previousReply, previousAttachments string
		err = tx.QueryRowContext(ctx, "SELECT turn_id,body,reply_to,attachments FROM messages WHERE id=?", messageID).Scan(&turn, &previous, &previousReply, &previousAttachments)
		switch {
		case err == nil:
			if previous != text || previousReply != reply || previousAttachments != string(attachments) {
				return ErrInvalid
			}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if approve {
			if err := approveLatestPlan(ctx, tx, value, reply); err != nil {
				return err
			}
			value.PlanMode = 0
		}
		var blocked int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM turns
		WHERE conversation_id=? AND state='interrupted' AND acknowledged=0)`, conversation).Scan(&blocked); err != nil {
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
			var exists int
			if err := tx.QueryRowContext(ctx, "SELECT 1 FROM messages WHERE conversation_id=? AND id=?", conversation, reply).Scan(&exists); err != nil {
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
				if _, err := tx.ExecContext(ctx, "UPDATE conversations SET model_alias=?,reasoning_effort=? WHERE id=?", selection.Alias, selection.Effort, conversation); err != nil {
					return err
				}
			}
			value.ReasoningEffort = selection.Effort
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM turns WHERE conversation_id=? AND state IN ('queued','running')`, conversation).Scan(&turn)
		if errors.Is(err, sql.ErrNoRows) {
			if s.QuotaConcurrentTurns > 0 {
				var active int
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM turns t JOIN conversations c ON c.id=t.conversation_id
				WHERE c.account_id=? AND t.state IN ('queued','running')`, account).Scan(&active); err != nil {
					return err
				}
				if active >= s.QuotaConcurrentTurns {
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
						if _, err := tx.ExecContext(ctx, "UPDATE conversations SET reasoning_effort='' WHERE id=?", conversation); err != nil {
							return err
						}
					}
				}
				if selectionErr != nil {
					return selectionErr
				}
			}
			turn = id.New("turn")
			if _, err := tx.ExecContext(ctx, "INSERT INTO turns(id,conversation_id,state,started_at,model_alias,reasoning_effort,plan_mode) VALUES(?,?,?,?,?,?,?)", turn, conversation, "queued", now(), alias, value.ReasoningEffort, value.PlanMode); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		for _, file := range files {
			var digest sql.NullString
			err := tx.QueryRowContext(ctx, "SELECT digest FROM files.files WHERE account_id=? AND path=?", account, file.Path).Scan(&digest)
			if err != nil {
				return err
			}
			if !digest.Valid {
				return ErrInvalid
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO messages(id,conversation_id,turn_id,role,body,reply_to,attachments,created_at) VALUES(?,?,?,?,?,?,?,?)",
			messageID, conversation, turn, role, text, reply, string(attachments), now()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO turn_inputs(turn_id,message_id) VALUES(?,?)", turn, messageID); err != nil {
			return err
		}
		if role == "goal" {
			key, used, ok := strings.Cut(request, ":")
			if !ok {
				return ErrInvalid
			}
			result, err := tx.ExecContext(ctx, "UPDATE goals SET last_turn=?,turns_used=turns_used+1 WHERE id=? AND conversation_id=? AND state='active' AND turns_used=?", turn, key, conversation, used)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				return ErrBusy
			}
		}
		if binding != "" {
			var active int
			if err := tx.QueryRowContext(ctx, "SELECT 1 FROM channel_bindings WHERE id=? AND account_id=? AND enabled=1 AND credential=?", binding, account, version).Scan(&active); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO channel_inputs VALUES(?,?,?)", messageID, binding, replyKey); err != nil {
				return err
			}
		}
		title := value.Title
		if value.Kind == "ordinary" && title == "新聊天" {
			runes := []rune(strings.SplitN(text, "\n", 2)[0])
			if len(runes) == 0 && len(files) > 0 {
				runes = []rune(files[0].Name)
			}
			title = string(runes[:min(36, len(runes))])
		}
		if _, err := tx.ExecContext(ctx, "UPDATE conversations SET updated_at=?,title=? WHERE id=?", now(), title, conversation); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, turn, "message", "")
	})
	if err == nil {
		s.signal()
	}
	return turn, err
}

func (s *Service) Stop(ctx context.Context, account, conversation string, manager bool) error {
	var turn string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		value, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if manager && value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Archived != 0 {
			return ErrArchived
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM turns WHERE conversation_id=? AND state IN ('queued','running')`, conversation).Scan(&turn)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE turns SET state='stopped',finished_at=? WHERE id=?", now(), turn); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, turn, "state", "stopped")
	})
	if err == nil && turn != "" {
		s.mu.Lock()
		if cancel := s.active[turn]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
	}
	return err
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertEvent(ctx context.Context, connection executor, conversation, turn, kind, body string) error {
	_, err := connection.ExecContext(ctx, "INSERT INTO events(conversation_id,turn_id,kind,body,created_at) VALUES(?,?,?,?,?)", conversation, turn, kind, body, now())
	return err
}

func (s *Service) Emit(ctx context.Context, conversation, turn, kind, body string) error {
	return insertEvent(ctx, s.DB, conversation, turn, kind, body)
}

func (s *Service) Run(ctx context.Context) {
	defer s.workers.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.dispatch(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("dispatch turn", "error", err)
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
	s.mu.Lock()
	available := s.MaxTurns - len(s.active)
	s.mu.Unlock()
	if available < 1 {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id,c.id,c.account_id,c.title,c.kind,c.cwd,coalesce(t.plan_mode,c.plan_mode),t.model_alias,t.reasoning_effort FROM turns t
	JOIN conversations c ON t.conversation_id=c.id WHERE c.paused=0 AND t.state IN ('queued','running')
	AND NOT EXISTS (SELECT 1 FROM turns pending WHERE pending.conversation_id=c.id AND pending.state='interrupted' AND pending.acknowledged=0)
	ORDER BY t.started_at,t.id`)
	if err != nil {
		return err
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.turn, &j.conversation, &j.account, &j.title, &j.kind, &j.cwd, &j.plan, &j.modelAlias, &j.effort); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, j := range jobs {
		if available == 0 {
			break
		}
		s.mu.Lock()
		if s.active[j.turn] != nil || s.runningConversations[j.conversation] {
			s.mu.Unlock()
			continue
		}
		run, cancel := context.WithCancel(ctx)
		s.active[j.turn] = cancel
		s.runningConversations[j.conversation] = true
		s.mu.Unlock()
		available--
		s.workers.Go(func() {
			defer func() {
				cancel()
				s.mu.Lock()
				delete(s.active, j.turn)
				delete(s.runningConversations, j.conversation)
				s.mu.Unlock()
				s.signal()
			}()
			if err := s.run(run, j); err != nil && run.Err() == nil {
				s.Log.Error("run turn", "turn", j.turn, "conversation", j.conversation, "error", fmt.Sprintf("%T", err))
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
	result, err := s.DB.ExecContext(ctx, `UPDATE turns SET acknowledged=1 WHERE id=? AND conversation_id=? AND state='interrupted'
	AND EXISTS (SELECT 1 FROM conversations WHERE id=? AND account_id=?)`, turn, conversation, conversation, account)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	err = s.Emit(ctx, conversation, turn, "state", "interrupted")
	s.signal()
	return err
}
