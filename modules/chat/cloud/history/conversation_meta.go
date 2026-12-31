package history

import (
	"bytes"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/host"
)

// DecodeKnowledgeContext reads a frozen message context. An empty object clears it.
func DecodeKnowledgeContext(raw json.RawMessage) (*KnowledgeReference, error) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var ref KnowledgeReference
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, err
	}
	if ref == (KnowledgeReference{}) {
		return nil, nil
	}
	if !KnowledgeReferenceWellFormed(ref) {
		return nil, host.ErrInvalid
	}
	return &ref, nil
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
		return nil, apperror.Wrap(host.ErrInvalid, "conversation_context_invalid", "Invalid conversation context", nil)
	}
	if value.Kind == "record" {
		var record struct{ Reference KnowledgeReference }
		if err := json.Unmarshal(object.Context, &record); err != nil || record.Reference.Record == "" {
			return nil, host.ErrInvalid
		}
		return &record.Reference, nil
	}
	if value.Kind != "knowledge" {
		return nil, nil
	}
	var page struct {
		PageID string `json:"pageId"`
	}
	if err := json.Unmarshal(object.Context, &page); err != nil {
		return nil, apperror.Wrap(host.ErrInvalid, "conversation_knowledge_context_invalid", "Invalid page context", nil)
	}
	ref := KnowledgeReference{PageID: page.PageID}
	if !KnowledgeReferenceWellFormed(ref) {
		return nil, host.ErrInvalid
	}
	return &ref, nil
}
