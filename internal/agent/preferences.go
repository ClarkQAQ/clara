package agent

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/blob"
	store "clara/internal/store/cloud"
	_ "golang.org/x/image/webp"
)

type Presentation struct {
	Title, Color, ModelAlias, Effort, RuntimeMode, AvatarPath *string
	Pinned                                                    *bool
}

func (s *Service) SetPresentation(ctx context.Context, account, conversation string, prefs Presentation) (*ent.Conversation, error) {
	var out *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		value, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind == "clara" {
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
		}
		if value.Locked && (prefs.Title != nil || prefs.Color != nil || prefs.ModelAlias != nil || prefs.Effort != nil || prefs.RuntimeMode != nil || prefs.AvatarPath != nil) {
			return ErrLocked
		}
		previous := *value
		if prefs.Title != nil {
			title := strings.TrimSpace(*prefs.Title)
			if len([]rune(title)) < 1 || len([]rune(title)) > 120 {
				return ErrInvalid
			}
			value.Title = title
			if err := cancelConversationTitleJob(ctx, s.DB, tx, conversation); err != nil {
				return err
			}
		}
		if prefs.Pinned != nil {
			if value.Kind != "ordinary" {
				return ErrNotOrdinary
			}
			if value.Temporary {
				return ErrTemporaryConversation
			}
			value.Pinned = *prefs.Pinned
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
			if name != "" && !isPersonalAgentAvatarPreset(name) {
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
		if prefs.RuntimeMode != nil {
			if !validRuntime(*prefs.RuntimeMode, value.Kind == "clara") {
				return ErrInvalid
			}
			value.RuntimeMode = *prefs.RuntimeMode
		}
		if prefs.ModelAlias != nil || prefs.Effort != nil {
			if prefs.ModelAlias != nil {
				value.ModelAlias = *prefs.ModelAlias
			}
			if prefs.Effort != nil {
				value.ReasoningEffort = *prefs.Effort
			}
			if s.SelectModel != nil && (value.ModelAlias != "" || value.ReasoningEffort != "") {
				if _, err := s.SelectModel(ctx, tx, value.AccountID, value.ModelAlias, value.ReasoningEffort); err != nil {
					return err
				}
			}
		}
		out, err = tx.Conversation.UpdateOneID(conversation).SetTitle(value.Title).SetColor(value.Color).
			SetPinned(value.Pinned).SetModelAlias(value.ModelAlias).SetReasoningEffort(value.ReasoningEffort).SetRuntimeMode(value.RuntimeMode).
			SetAvatarPath(value.AvatarPath).Save(ctx)
		if err != nil {
			return err
		}
		if err := s.recordPersonalAgentNameChange(ctx, tx, out, previous.Title); err != nil {
			return err
		}
		if err := s.recordModelChange(ctx, tx, &previous, conversationSelection(out), false); err != nil {
			return err
		}
		if previous.Title != out.Title || previous.Color != out.Color || previous.Pinned != out.Pinned ||
			previous.RuntimeMode != out.RuntimeMode || previous.ModelAlias != out.ModelAlias || previous.ReasoningEffort != out.ReasoningEffort || previous.AvatarPath != out.AvatarPath {
			store.MarkChangeAfterCommit(ctx, tx)
		}
		if !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return nil
	})
	return out, err
}

func ResolvePersonalAgentAvatarPath(name string) string {
	if strings.HasPrefix(name, "preset:") && !isPersonalAgentAvatarPreset(name) {
		return claraFaceAvatar
	}
	return name
}

func isPersonalAgentAvatarPreset(name string) bool {
	return slices.Contains([]string{
		claraFaceAvatar,
		"preset:personal-agent/star", "preset:personal-agent/moon", "preset:personal-agent/cloud", "preset:personal-agent/flower",
		"preset:personal-agent/rabbit", "preset:personal-agent/cat", "preset:personal-agent/headphones", "preset:personal-agent/glasses",
	}, name)
}

func (s *Service) ControlClara(ctx context.Context, account, conversation, action string) (*ent.Conversation, error) {
	var out *ent.Conversation
	var stopping job
	var cancelOperation string
	var activeTick string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		value, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "clara" {
			return ErrInvalid
		}
		switch action {
		case "pause":
			if err := tx.Conversation.UpdateOneID(conversation).SetPaused(true).Exec(ctx); err != nil {
				return err
			}
			if err := tx.ResidentAgent.Update().Where(residentagent.ConversationIDEQ(conversation)).SetPaused(true).Exec(ctx); err != nil {
				return err
			}
			operation, err := tx.ContextOperation.Query().Where(manualContextOperation(conversation)...).Only(ctx)
			if err == nil {
				cancelOperation = operation.Key
				if err := s.beginContextStop(ctx, tx, conversation, operation); err != nil {
					return err
				}
			} else if !ent.IsNotFound(err) {
				return err
			}
			active, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation), run.StateIn(run.StateRunning, run.StateStopping)).Only(ctx)
			if ent.IsNotFound(err) {
				break
			}
			if err != nil {
				return err
			}
			if active.BackgroundTick {
				activeTick = active.ID
				break
			}
			stopping = job{turn: active.ID, conversation: conversation, account: account, kind: "clara"}
			if err := s.beginTurnStop(ctx, tx, stopping, active.State); err != nil {
				return err
			}
		case "restart":
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
			if err := ensureNotStopping(ctx, tx, conversation); err != nil {
				return err
			}
			if err := tx.Conversation.UpdateOneID(conversation).SetPaused(false).SetQueuePaused(false).Exec(ctx); err != nil {
				return err
			}
			if err := tx.ResidentAgent.Update().Where(residentagent.ConversationIDEQ(conversation)).SetPaused(false).Exec(ctx); err != nil {
				return err
			}
			if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
				return err
			}
		case "reset", "clear_messages":
			if err := ensureIdle(ctx, tx, conversation); err != nil {
				return err
			}
			unconfirmed, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation),
				run.StateEQ(run.StateInterrupted), run.AcknowledgedEQ(false)).Exist(ctx)
			if err != nil {
				return err
			}
			if unconfirmed {
				return ErrConfirmation
			}
			queued, err := tx.Submission.Query().Where(submission.ConversationIDEQ(conversation), submission.StatusEQ(submission.StatusQueued)).Exist(ctx)
			if err != nil {
				return err
			}
			pending, err := tx.ResidentEvent.Query().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(conversation)),
				residentevent.DeliveredEQ(false), residentevent.KindNEQ(personalAgentNameChangedEvent)).Exist(ctx)
			if err != nil {
				return err
			}
			if queued || pending {
				return ErrBusy
			}
			if err := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(conversation)).
				SetHistory([]byte("[]")).ClearPromptWindow().AddVersion(1).Exec(ctx); err != nil {
				return err
			}
			if err := resetProjectContextFloor(ctx, tx, value); err != nil {
				return err
			}
			if action == "clear_messages" {
				if err := s.clearClaraMessages(ctx, tx, value); err != nil {
					return err
				}
			}
		default:
			return ErrInvalid
		}
		out, err = tx.Conversation.Get(ctx, conversation)
		if err == nil && !value.Temporary {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return err
	})
	if err != nil {
		return out, err
	}
	if stopping.turn != "" {
		s.cancelStoppingTurn(stopping)
	}
	if activeTick != "" {
		s.mu.Lock()
		cancel := s.active[activeTick]
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	if cancelOperation != "" {
		s.cancelStoppingContext(conversation, cancelOperation)
	}
	s.signal()
	return out, nil
}
