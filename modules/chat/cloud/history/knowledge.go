package history

import (
	"context"
	"encoding/json"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/host"
)

// A provider is keyed by the primary JSON field of its record reference.
// It must verify the current account's access on every call.
type contextResolver func(context.Context, *ent.Client, string, map[string]string) (string, error)

func HasRecordContexts() bool { return len(recordContexts) > 0 }

type KnowledgeReference struct {
	Record string `json:"-"`
	PageID string `json:"pageId,omitempty"`
}

func (ref KnowledgeReference) MarshalJSON() ([]byte, error) {
	if ref.Record != "" {
		return []byte(ref.Record), nil
	}
	type plain KnowledgeReference
	return json.Marshal(plain(ref))
}

func (ref *KnowledgeReference) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*ref = KnowledgeReference{}
	if id, ok := fields["pageId"]; ok {
		if err := json.Unmarshal(id, &ref.PageID); err != nil {
			return err
		}
		delete(fields, "pageId")
	}
	if len(fields) != 0 {
		if ref.PageID != "" {
			return host.ErrInvalid
		}
		canonical, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		ref.Record = string(canonical)
	}
	return nil
}

// ResolveRecord returns the checked identity fields for matching conversations
// and fresh context for this message. Never substitute another active target.
func (ref KnowledgeReference) ResolveRecord(ctx context.Context, client *ent.Client, account string) (map[string]string, string, error) {
	var fields map[string]string
	if ref.PageID != "" || json.Unmarshal([]byte(ref.Record), &fields) != nil || len(fields) == 0 {
		return nil, "", host.ErrInvalid
	}
	var resolve contextResolver
	for key, provider := range recordContexts {
		if fields[key] != "" {
			if resolve != nil {
				return nil, "", host.ErrInvalid
			}
			resolve = provider
		}
	}
	if resolve == nil {
		return nil, "", apperror.Wrap(host.ErrInvalid, "chat_record_unavailable", "The record is unavailable. Restore access and retry.", nil)
	}
	text, err := resolve(ctx, client, account, fields)
	return fields, text, err
}

func DecodeKnowledgeReferences(raw json.RawMessage) ([]KnowledgeReference, error) {
	var references []KnowledgeReference
	if len(raw) == 0 {
		return nil, nil
	}
	err := json.Unmarshal(raw, &references)
	if len(references) == 0 {
		references = nil
	}
	return references, err
}

func EncodeKnowledgeReferences(references []KnowledgeReference) json.RawMessage {
	if len(references) == 0 {
		return json.RawMessage("[]")
	}
	raw, _ := json.Marshal(references)
	return raw
}

func KnowledgeReferenceWellFormed(ref KnowledgeReference) bool {
	if ref.Record != "" {
		return ref.PageID == "" && json.Valid([]byte(ref.Record))
	}
	validID := func(value string) bool {
		return len(value) <= 128 && !strings.ContainsAny(value, "/\\?# \t\r\n\x00")
	}
	return ref.PageID != "" && validID(ref.PageID)
}
