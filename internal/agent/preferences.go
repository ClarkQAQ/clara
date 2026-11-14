package agent

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/query"
	_ "golang.org/x/image/webp"
)

type Presentation struct {
	Title, Color, ModelAlias, Effort, AvatarPath *string
	Pinned                                       *bool
}

func (s *Service) SetPresentation(ctx context.Context, account, conversation string, prefs Presentation) (query.Conversation, error) {
	var out query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if value.Locked != 0 && (prefs.Title != nil || prefs.Color != nil || prefs.ModelAlias != nil || prefs.Effort != nil || prefs.AvatarPath != nil) {
			return ErrLocked
		}
		if prefs.Title != nil {
			title := strings.TrimSpace(*prefs.Title)
			if len([]rune(title)) < 1 || len([]rune(title)) > 120 {
				return ErrInvalid
			}
			value.Title = title
			if err := cancelConversationTitleJob(ctx, tx, conversation); err != nil {
				return err
			}
		}
		if prefs.Pinned != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			if value.Temporary != 0 {
				return ErrTemporaryConversation
			}
			value.Pinned = flag(*prefs.Pinned)
		}
		if prefs.Color != nil {
			if value.Kind != "clara" || !slices.Contains([]string{"gray", "blue", "yellow", "pink", "lime", "purple"}, *prefs.Color) {
				return ErrInvalid
			}
			value.Color = *prefs.Color
		}
		if prefs.AvatarPath != nil {
			if value.Kind != "clara" {
				return ErrInvalid
			}
			name := *prefs.AvatarPath
			if name != "" && !isClaraAvatarPreset(name) {
				clean, err := blob.Clean(name)
				if err != nil || clean != name || s.Blobs == nil {
					return ErrInvalid
				}
				info, err := s.Blobs.Stat(ctx, account, name)
				if err != nil || info.Mode.IsDir() || info.Size > 5<<20 {
					return ErrInvalid
				}
				body, err := s.Blobs.Read(ctx, account, name)
				if err != nil {
					return err
				}
				config, _, err := image.DecodeConfig(bytes.NewReader(body))
				if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > 4096 || config.Height > 4096 {
					return ErrInvalid
				}
			}
			value.AvatarPath = name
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
		err = q.UpdateAgentPresentation(ctx, query.UpdateAgentPresentationParams{
			ID: conversation, Title: value.Title, Color: value.Color, Pinned: value.Pinned,
			ModelAlias: value.ModelAlias, ReasoningEffort: value.ReasoningEffort, AvatarPath: value.AvatarPath,
		})
		out = value
		return err
	})
	return out, err
}

func isClaraAvatarPreset(name string) bool {
	return slices.Contains([]string{
		claraFaceAvatar,
		"preset:clara/gentle", "preset:clara/happy", "preset:clara/shy",
		"preset:clara/surprised", "preset:clara/wink", "preset:clara/sleepy",
	}, name)
}

func (s *Service) ControlClara(ctx context.Context, account, conversation, action string) (query.Conversation, error) {
	var out query.Conversation
	var cancelTurn, cancelOperation string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if value.Kind != "clara" {
			return ErrInvalid
		}
		switch action {
		case "pause":
			if err := q.PauseAgentConversation(ctx, conversation); err != nil {
				return err
			}
			cancelOperation, err = q.ActiveManualContextOperation(ctx, conversation)
			if err == nil {
				if err := pauseAfterContextOperation(ctx, tx, conversation, cancelOperation, "stopped"); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			run, err := q.AgentRunningCheckpoint(ctx, conversation)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			cancelTurn = run.ID
			state, err := readRunCheckpoint(ctx, q, conversation, run.Checkpoint)
			if err != nil {
				return err
			}
			if err := recoverDeliveries(ctx, tx, cancelTurn, state); err != nil {
				return err
			}
			status, detail := "stopped", ""
			if state.recoverPending() {
				status, detail = "interrupted", "有操作结果未知。请核对状态，再发送新消息继续。"
			}
			if err := finishTurn(ctx, tx, job{turn: cancelTurn, conversation: conversation}, state, status, detail); err != nil {
				return err
			}
		case "restart":
			if err := q.ResumeAgentConversation(ctx, conversation); err != nil {
				return err
			}
			if err := queueChanged(ctx, tx, conversation); err != nil {
				return err
			}
		case "reset":
			if err := ensureIdle(ctx, tx, conversation); err != nil {
				return err
			}
			unconfirmed, err := q.AgentUnconfirmedCount(ctx, conversation)
			if err != nil {
				return err
			}
			if unconfirmed != 0 {
				return ErrConfirmation
			}
			pending, err := q.AgentQueuedInputCount(ctx, query.AgentQueuedInputCountParams{
				ConversationID: conversation, AgentID: conversation,
			})
			if err != nil {
				return err
			}
			if pending != 0 {
				return ErrBusy
			}
			if err := q.ResetAgentWorkingContext(ctx, conversation); err != nil {
				return err
			}
			if err := q.ResetAgentContextFloor(ctx, conversation); err != nil {
				return err
			}
		default:
			return ErrInvalid
		}
		out, err = q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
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
	if cancelOperation != "" {
		s.cancelContextWork(cancelOperation)
	}
	s.signal()
	return out, nil
}
