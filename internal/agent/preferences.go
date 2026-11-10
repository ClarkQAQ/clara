package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"clara-cloud/internal/db/query"
)

type Presentation struct {
	Title, Color, ModelAlias, Effort *string
	Pinned                           *bool
}

func (s *Service) SetPresentation(ctx context.Context, account, conversation string, prefs Presentation) (query.Conversation, error) {
	var out query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		value, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if prefs.Title != nil {
			title := strings.TrimSpace(*prefs.Title)
			if len([]rune(title)) < 1 || len([]rune(title)) > 120 {
				return ErrInvalid
			}
			value.Title = title
		}
		if prefs.Pinned != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			value.Pinned = flag(*prefs.Pinned)
		}
		if prefs.Color != nil {
			if value.Kind != "clara" || !slices.Contains([]string{"gray", "blue", "yellow", "pink", "lime", "purple"}, *prefs.Color) {
				return ErrInvalid
			}
			value.Color = *prefs.Color
		}
		if prefs.ModelAlias != nil || prefs.Effort != nil {
			if prefs.ModelAlias != nil {
				value.ModelAlias = *prefs.ModelAlias
			}
			if prefs.Effort != nil {
				value.ReasoningEffort = *prefs.Effort
			}
			if s.SelectModel != nil && (value.ModelAlias != "" || value.ReasoningEffort != "") {
				if _, err := s.SelectModel(ctx, tx, value.ModelAlias, value.ReasoningEffort); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx, "UPDATE conversations SET title=?,color=?,pinned=?,model_alias=?,reasoning_effort=? WHERE id=?",
			value.Title, value.Color, value.Pinned, value.ModelAlias, value.ReasoningEffort, conversation)
		out = value
		return err
	})
	return out, err
}

func (s *Service) ControlClara(ctx context.Context, account, conversation, action string) (query.Conversation, error) {
	var out query.Conversation
	var cancelTurn string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		value, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if value.Kind != "clara" {
			return ErrInvalid
		}
		switch action {
		case "pause":
			if _, err := tx.ExecContext(ctx, "UPDATE conversations SET paused=1 WHERE id=?", conversation); err != nil {
				return err
			}
			var raw []byte
			err := tx.QueryRowContext(ctx, "SELECT id,checkpoint FROM turns WHERE conversation_id=? AND state='running'", conversation).Scan(&cancelTurn, &raw)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			var state checkpoint
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &state); err != nil {
					return err
				}
			}
			status, detail := "stopped", ""
			if state.recoverPending() {
				status, detail = "interrupted", "有操作结果未知。请核对状态，再发送新消息继续。"
			}
			if err := finishTurn(ctx, tx, job{turn: cancelTurn, conversation: conversation}, &state, status, detail); err != nil {
				return err
			}
		case "restart":
			if _, err := tx.ExecContext(ctx, "UPDATE conversations SET paused=0 WHERE id=?", conversation); err != nil {
				return err
			}
		case "reset":
			if err := ensureIdle(ctx, tx, conversation); err != nil {
				return err
			}
			var pending int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM turns WHERE conversation_id=? AND state='interrupted' AND acknowledged=0", conversation).Scan(&pending); err != nil {
				return err
			}
			if pending != 0 {
				return ErrConfirmation
			}
			if _, err := tx.ExecContext(ctx, `UPDATE conversations SET seed=NULL,context_floor=max(context_floor,
				coalesce((SELECT max(rowid) FROM turns WHERE conversation_id=?),0)) WHERE id=?`, conversation, conversation); err != nil {
				return err
			}
		default:
			return ErrInvalid
		}
		out, err = query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		return err
	})
	if err != nil {
		return out, err
	}
	if cancelTurn != "" {
		s.mu.Lock()
		if cancel := s.active[cancelTurn]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
	}
	s.signal()
	return out, nil
}
