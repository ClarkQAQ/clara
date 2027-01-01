package conversation

import (
	"bytes"
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

const maxConversationMetaBytes = 64 << 10

func normalizeConversationMeta(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(raw) > maxConversationMetaBytes {
		return nil, host.ErrInvalid
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, apperror.Wrap(host.ErrInvalid, "conversation_metadata_invalid", "Conversation metadata must be a JSON object", nil)
	}
	return json.Marshal(object)
}

func mergeConversationMeta(current, patch json.RawMessage) (json.RawMessage, error) {
	base, err := normalizeConversationMeta(current)
	if err != nil {
		return nil, err
	}
	patch, err = normalizeConversationMeta(patch)
	if err != nil {
		return nil, err
	}
	var target, changes map[string]json.RawMessage
	_ = json.Unmarshal(base, &target)
	_ = json.Unmarshal(patch, &changes)
	for key, value := range changes {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(target, key)
			continue
		}
		if bytes.HasPrefix(bytes.TrimSpace(value), []byte("{")) {
			previous := target[key]
			if !bytes.HasPrefix(bytes.TrimSpace(previous), []byte("{")) {
				previous = json.RawMessage("{}")
			}
			value, err = mergeConversationMeta(previous, value)
			if err != nil {
				return nil, err
			}
		}
		target[key] = value
	}
	raw, err := json.Marshal(target)
	if len(raw) > maxConversationMetaBytes {
		return nil, host.ErrInvalid
	}
	return raw, err
}

func EqualConversationMeta(a, b json.RawMessage) bool {
	if len(a) == 0 {
		a = json.RawMessage("{}")
	}
	if len(b) == 0 {
		b = json.RawMessage("{}")
	}
	var canonical [2][]byte
	for i, input := range []json.RawMessage{a, b} {
		decoder := json.NewDecoder(bytes.NewReader(input))
		decoder.UseNumber()
		var value any
		if decoder.Decode(&value) != nil {
			return false
		}
		canonical[i], _ = json.Marshal(value)
	}
	return bytes.Equal(canonical[0], canonical[1])
}

func encodeKnowledgeContext(ref *chatlog.KnowledgeReference) (json.RawMessage, error) {
	if ref == nil {
		return json.RawMessage("{}"), nil
	}
	frozen, err := ref.FreezeRecord()
	if err != nil {
		return nil, err
	}
	return json.Marshal(frozen)
}

func (s *Service) validateConversationMeta(ctx context.Context, client *ent.Client, chat *ent.Conversation) error {
	ref, err := chatlog.ConversationKnowledgeContext(chat)
	if err != nil || ref == nil {
		return err
	}
	return s.References.ValidateKnowledgeReferences(ctx, client, chat.AccountID, []chatlog.KnowledgeReference{*ref})
}
