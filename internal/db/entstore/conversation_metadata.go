package entstore

import (
	"context"
	"encoding/json"

	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/submission"
)

func (s *Store) migrateConversationMetadata(ctx context.Context) error {
	return s.Write(ctx, func(tx *ent.Tx) error {
		chats, err := tx.Conversation.Query().Where(conversation.KnowledgePageIDNEQ("")).All(ctx)
		if err != nil {
			return err
		}
		for _, chat := range chats {
			meta := make(map[string]json.RawMessage)
			if len(chat.Meta) > 0 {
				if err := json.Unmarshal(chat.Meta, &meta); err != nil {
					return err
				}
			}
			if meta == nil {
				meta = make(map[string]json.RawMessage)
			}
			ref := struct {
				SpaceID string `json:"spaceId"`
				PageID  string `json:"pageId"`
			}{chat.KnowledgeSpaceID, chat.KnowledgePageID}
			frozen, err := json.Marshal(ref)
			if err != nil {
				return err
			}
			if _, exists := meta["context"]; !exists {
				meta["context"], err = json.Marshal(struct {
					Kind    string `json:"kind"`
					SpaceID string `json:"spaceId"`
					PageID  string `json:"pageId"`
				}{"knowledge", ref.SpaceID, ref.PageID})
				if err != nil {
					return err
				}
			}
			raw, err := json.Marshal(meta)
			if err != nil {
				return err
			}
			messages, err := tx.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("user")).
				Select(message.FieldID, message.FieldKnowledgeContext).All(ctx)
			if err != nil {
				return err
			}
			for _, item := range messages {
				if emptyKnowledgeContext(item.KnowledgeContext) {
					if err := tx.Message.UpdateOneID(item.ID).SetKnowledgeContext(frozen).Exec(ctx); err != nil {
						return err
					}
				}
			}
			pending, err := tx.Submission.Query().Where(submission.ConversationIDEQ(chat.ID)).
				Select(submission.FieldID, submission.FieldKnowledgeContext).All(ctx)
			if err != nil {
				return err
			}
			for _, item := range pending {
				if emptyKnowledgeContext(item.KnowledgeContext) {
					if err := tx.Submission.UpdateOneID(item.ID).SetKnowledgeContext(frozen).Exec(ctx); err != nil {
						return err
					}
				}
			}
			if err := tx.Conversation.UpdateOneID(chat.ID).SetMeta(raw).SetKnowledgeSpaceID("").SetKnowledgePageID("").Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

func emptyKnowledgeContext(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && len(object) == 0
}
