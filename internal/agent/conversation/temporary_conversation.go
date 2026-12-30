package conversation

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationcreaterequest"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
	"clara/internal/agent/suggestions"
	"clara/internal/agent/terminals"
	"clara/internal/apperror"
	"clara/internal/composer"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

var ErrTemporaryConversation = apperror.New("temporary_chat_unsaved", "Save the temporary chat to history first")

func (s *Service) CreateTemporaryConversation(ctx context.Context, account, title, request string, meta ...json.RawMessage) (*ent.Conversation, error) {
	return s.CreateConversation(ctx, account, title, "", false, "", request, true, composer.ModelSelection{}, ConversationCreationOptions{}, meta...)
}

func (s *Service) SaveTemporaryConversation(ctx context.Context, account, id string) (*ent.Conversation, error) {
	if id == "" {
		return nil, host.ErrInvalid
	}
	var saved *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		value, err := runevents.LockOwnedConversation(ctx, s.DB, tx, account, id)
		if err != nil {
			return err
		}
		if value.Kind != conversation.KindOrdinary {
			return host.ErrNotOrdinary
		}
		if !value.Temporary {
			saved = value
			return nil
		}
		latest, err := tx.Message.Query().Where(message.ConversationIDEQ(id), message.RoleEQ("assistant"),
			func(m *entsql.Selector) {
				r := entsql.Table(run.Table)
				m.Where(entsql.Exists(entsql.Select(r.C(run.FieldID)).From(r).Where(entsql.And(
					entsql.ColumnsEQ(r.C(run.FieldID), m.C(message.FieldTurnID)),
					entsql.ColumnsEQ(r.C(run.FieldConversationID), m.C(message.FieldConversationID)),
					entsql.EQ(r.C(run.FieldKind), run.KindOrdinary),
					entsql.EQ(r.C(run.FieldState), run.StateCompleted),
				))))
			}).Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if err := s.Blobs.PublishTemporaryChatFiles(ctx, tx, account, id); err != nil {
			return err
		}
		saved, err = tx.Conversation.UpdateOneID(id).SetTemporary(false).
			SetUpdatedAt(host.Now()).SetReadSequence(max(value.ReadSequence, latest)).Save(ctx)
		if err == nil {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		return err
	})
	return saved, err
}

func (s *Service) DiscardTemporaryConversation(ctx context.Context, account, id string) error {
	if id == "" {
		return host.ErrInvalid
	}
	var turn, operation string
	var deleted bool
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return ent.MaskNotFound(err)
		}
		value, err := runevents.LockOwnedConversation(ctx, s.DB, tx, account, id)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || !value.Temporary {
			return err
		}
		turn, err = temporaryActiveTurn(ctx, tx, id)
		if err != nil {
			return err
		}
		operation, err = tx.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(id),
			contextoperation.TurnIDEQ(""), runevents.ActiveContextOperationState()).
			Select(contextoperation.FieldKey).String(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		deleted = true
		return s.deleteTemporaryConversation(ctx, tx, value)
	})
	if err == nil && deleted {
		s.Titles.CancelConversationTitle(id)
		s.Terminals.Destroy(ctx, account, id)
	}
	if err == nil && turn != "" {
		s.Scheduler.CancelTurns([]string{turn})
	}
	if err == nil && operation != "" {
		s.Context.CancelContextWork(operation)
	}
	return err
}

func temporaryActiveTurn(ctx context.Context, tx *ent.Tx, id string) (string, error) {
	turn, err := tx.Run.Query().Where(run.ConversationIDEQ(id), run.KindEQ(run.KindOrdinary),
		runevents.ActiveRunState()).OnlyID(ctx)
	return turn, ent.MaskNotFound(err)
}

func (s *Service) deleteTemporaryConversation(ctx context.Context, tx *ent.Tx, value *ent.Conversation) error {
	if err := tx.ConversationCreateRequest.Update().Where(
		conversationcreaterequest.AccountIDEQ(value.AccountID),
		conversationcreaterequest.ConversationIDEQ(value.ID),
		conversationcreaterequest.TemporaryEQ(true),
	).SetTitle("").Exec(ctx); err != nil {
		return err
	}
	if err := store.DeleteConversationDeliveries(ctx, tx, value.ID); err != nil {
		return err
	}
	if err := s.Blobs.ReleaseChatFiles(ctx, tx, value.AccountID, value.ID, true); err != nil {
		return err
	}
	if err := terminals.RetireWindows(ctx, tx, value.ID); err != nil {
		return err
	}
	s.Suggestions.CancelSuggestionAfterCommit(tx, value.SuggestionTurnID)
	return tx.Conversation.DeleteOneID(value.ID).Exec(ctx)
}

func (s *Service) PruneTemporaryConversations(ctx context.Context) error {
	cutoff := host.Now() - s.Blobs.Limits().TemporaryTTL.Milliseconds()
	pending, err := s.DB.Conversation.Query().Where(conversation.TemporaryEQ(true), conversation.UpdatedAtLTE(cutoff)).
		Select(conversation.FieldID, conversation.FieldAccountID).Order(conversation.ByID()).All(ctx)
	if err != nil {
		return err
	}
	for _, item := range pending {
		var deleted bool
		var turn string
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, item.AccountID); err != nil {
				return ent.MaskNotFound(err)
			}
			row, err := s.DB.LockConversation(ctx, tx, item.ID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if !row.Temporary || row.UpdatedAt > cutoff {
				return nil
			}
			busy, err := tx.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(row.ID),
				contextoperation.TurnIDEQ(""), runevents.ActiveContextOperationState()).Exist(ctx)
			if err != nil || busy {
				return err
			}
			latest, err := tx.Event.Query().Where(event.ConversationIDEQ(row.ID), event.KindNEQ(suggestions.PromptSuggestionEvent)).
				Order(event.ByID(entsql.OrderDesc())).First(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if latest != nil && latest.CreatedAt > cutoff {
				return nil
			}
			turn, err = temporaryActiveTurn(ctx, tx, row.ID)
			if err != nil {
				return err
			}
			if err := s.deleteTemporaryConversation(ctx, tx, row); err != nil {
				return err
			}
			deleted = true
			return nil
		})
		if err != nil {
			return err
		}
		if deleted {
			s.Titles.CancelConversationTitle(item.ID)
			s.Terminals.Destroy(ctx, item.AccountID, item.ID)
		}
		if turn != "" {
			s.Scheduler.CancelTurns([]string{turn})
		}
	}
	return nil
}
