package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

type persistentPlan struct {
	s *Service
	j job
}

func (p persistentPlan) GetPlan(ctx context.Context) (tool.PlanState, error) {
	var plan tool.PlanState
	var raw string
	err := p.s.DB.QueryRowContext(ctx, "SELECT body FROM events WHERE conversation_id=? AND kind='plan' ORDER BY sequence DESC LIMIT 1", p.j.conversation).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal([]byte(raw), &plan)
}

func (p persistentPlan) SetPlan(ctx context.Context, plan tool.PlanState) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return p.s.Emit(ctx, p.j.conversation, p.j.turn, "plan", string(raw))
}

func (s *Service) SetPlanMode(ctx context.Context, account, conversation string, enabled bool) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		item, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if item.Archived != 0 {
			return ErrArchived
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE conversations SET plan_mode=? WHERE id=?", enabled, conversation); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, "", "mode", "")
	})
}

type historySource struct {
	turn    string
	raw     []byte
	history []model.Message
}

func readHistory(ctx context.Context, tx *sql.Tx, conversation string) (historySource, error) {
	var source historySource
	err := tx.QueryRowContext(ctx, `SELECT id,checkpoint FROM turns WHERE conversation_id=? AND checkpoint IS NOT NULL AND rowid>(SELECT context_floor FROM conversations WHERE id=turns.conversation_id)
	ORDER BY started_at DESC,rowid DESC LIMIT 1`, conversation).Scan(&source.turn, &source.raw)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.QueryRowContext(ctx, "SELECT seed FROM conversations WHERE id=?", conversation).Scan(&source.raw); err != nil {
			return source, err
		}
		if len(source.raw) == 0 {
			return source, nil
		}
		return source, json.Unmarshal(source.raw, &source.history)
	}
	if err != nil {
		return source, err
	}
	var state checkpoint
	if err := json.Unmarshal(source.raw, &state); err != nil {
		return source, err
	}
	state.recoverPending()
	source.history = state.History
	return source, nil
}

func (s *Service) Branch(ctx context.Context, account, conversation, title, messageID string) (query.Conversation, error) {
	var out query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		source, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if source.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		title = strings.TrimSpace(title)
		if title == "" {
			runes := []rune(source.Title)
			title = "分支 · " + string(runes[:min(110, len(runes))])
		}
		if len([]rune(title)) > 120 {
			return ErrInvalid
		}
		var through int64
		var history historySource
		if messageID == "" {
			history, err = readHistory(ctx, tx, conversation)
		} else {
			history.history, through, err = branchHistory(ctx, tx, conversation, messageID)
		}
		if err != nil {
			return err
		}
		raw, err := json.Marshal(history.history)
		if err != nil {
			return err
		}
		key := id.New("chat")
		_, err = tx.ExecContext(ctx, `INSERT INTO conversations(id,account_id,title,kind,updated_at,seed) VALUES(?,?,?,?,?,?)`, key, account, title, "ordinary", now(), raw)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,reply_to,attachments,created_at,plan_proposal)
		SELECT ? || ':' || id,?,'',role,body,CASE WHEN reply_to='' THEN '' ELSE ? || ':' || reply_to END,attachments,created_at,plan_proposal
		FROM messages WHERE conversation_id=? AND (?=0 OR sequence<=?) ORDER BY sequence`, key, key, key, conversation, through, through)
		if err != nil {
			return err
		}
		out, err = query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: key})
		return err
	})
	return out, err
}

func branchHistory(ctx context.Context, tx *sql.Tx, conversation, messageID string) ([]model.Message, int64, error) {
	var through int64
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT m.sequence,t.checkpoint FROM messages m
	LEFT JOIN turns t ON t.id=m.turn_id AND t.conversation_id=m.conversation_id
	WHERE m.conversation_id=? AND m.id=? AND m.role='assistant'`, conversation, messageID).Scan(&through, &raw)
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > 0 {
		var state checkpoint
		if err := json.Unmarshal(raw, &state); err != nil {
			return nil, 0, err
		}
		state.recoverPending()
		if len(state.History) > 0 {
			return state.History, through, nil
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT role,body,attachments FROM messages
	WHERE conversation_id=? AND sequence<=? AND role<>'attachment' ORDER BY sequence`, conversation, through)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var history []model.Message
	for rows.Next() {
		var role, body, attachments string
		if err := rows.Scan(&role, &body, &attachments); err != nil {
			return nil, 0, err
		}
		if role == "assistant" {
			history = append(history, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: body}}})
			continue
		}
		body, err = withAttachments(body, attachments)
		if err != nil {
			return nil, 0, err
		}
		history = append(history, model.NewUserMessage(body))
	}
	return history, through, rows.Err()
}

func (s *Service) Compress(ctx context.Context, account, conversation string) error {
	selected, err := s.Get(ctx, account, conversation)
	if err != nil {
		return err
	}
	language, modelErr := s.languageModel(ctx, account, selected.ModelAlias, selected.ReasoningEffort)
	if modelErr != nil || language == nil {
		return ErrInvalid
	}
	var source historySource
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation}); err != nil {
			return err
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		var err error
		source, err = readHistory(ctx, tx, conversation)
		return err
	})
	if err != nil {
		return err
	}
	compactor := modelCompactor(language)
	compactor.Force = true
	history, err := compactor.Fit(ctx, language, "", source.history, nil)
	if err != nil || len(history) == 0 {
		return ErrInvalid
	}
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		current, err := readHistory(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if current.turn != source.turn || !bytes.Equal(current.raw, source.raw) {
			return ErrBusy
		}
		if current.turn == "" {
			raw, err := json.Marshal(history)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "UPDATE conversations SET seed=? WHERE id=?", raw, conversation)
			return err
		}
		raw, err := json.Marshal(checkpoint{History: history})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE turns SET checkpoint=? WHERE id=?", raw, current.turn)
		return err
	})
}
