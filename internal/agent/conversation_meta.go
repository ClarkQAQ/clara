package agent

import (
	"bytes"
	"clara/internal/apperror"
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
)

const maxConversationMetaBytes = 64 << 10

func normalizeConversationMeta(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(raw) > maxConversationMetaBytes {
		return nil, ErrInvalid
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, apperror.Wrap(ErrInvalid, "conversation_metadata_invalid", "Conversation metadata must be a JSON object", nil)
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
		return nil, ErrInvalid
	}
	return raw, err
}

func equalConversationMeta(a, b json.RawMessage) bool {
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

// DecodeKnowledgeContext reads a frozen message context. An empty object clears it.
func DecodeKnowledgeContext(raw json.RawMessage) (*KnowledgeReference, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var ref KnowledgeReference
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, err
	}
	if ref.PageID == "" {
		return nil, nil
	}
	if !knowledgeReferenceWellFormed(ref) {
		return nil, ErrInvalid
	}
	return &ref, nil
}

func encodeKnowledgeContext(ref *KnowledgeReference) json.RawMessage {
	if ref == nil || ref.PageID == "" {
		return json.RawMessage("{}")
	}
	raw, _ := json.Marshal(ref)
	return raw
}

func ConversationKnowledgeContext(chat *ent.Conversation) (*KnowledgeReference, error) {
	if len(chat.Meta) == 0 {
		return nil, nil
	}
	var object struct {
		Context json.RawMessage `json:"context"`
	}
	if err := json.Unmarshal(chat.Meta, &object); err != nil {
		return nil, err
	}
	if len(object.Context) == 0 || bytes.Equal(bytes.TrimSpace(object.Context), []byte("null")) {
		return nil, nil
	}
	var value struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(object.Context, &value); err != nil {
		return nil, apperror.Wrap(ErrInvalid, "conversation_context_invalid", "Invalid conversation context", nil)
	}
	if value.Kind != "knowledge" {
		return nil, nil
	}
	var ref KnowledgeReference
	if err := json.Unmarshal(object.Context, &ref); err != nil {
		return nil, apperror.Wrap(ErrInvalid, "conversation_knowledge_context_invalid", "Invalid page context", nil)
	}
	if !knowledgeReferenceWellFormed(ref) {
		return nil, ErrInvalid
	}
	return &ref, nil
}

func (s *Service) validateConversationMeta(ctx context.Context, client *ent.Client, chat *ent.Conversation) error {
	if len(chat.Meta) > 0 && json.Unmarshal(chat.Meta, &groupPreferences{}) != nil {
		return ErrInvalid
	}
	ref, err := ConversationKnowledgeContext(chat)
	if err != nil || ref == nil {
		return err
	}
	return s.ValidateKnowledgeReferences(ctx, client, chat.AccountID, []KnowledgeReference{*ref})
}
