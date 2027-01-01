package history

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/records"
)

// A provider is keyed by the primary JSON field of its record reference.
// It must verify the current account's access on every call.
type contextResolver func(context.Context, *ent.Client, string, map[string]string) (string, error)

type recordHooks = records.Hooks

func HasRecordContexts() bool { return len(recordContexts) > 0 }

func recordKey(fields map[string]string) (string, error) {
	var found string
	for key := range recordContexts {
		if fields[key] != "" {
			if found != "" {
				return "", host.ErrInvalid
			}
			found = key
		}
	}
	return found, nil
}

// RecordHooks returns the optional callbacks for an authorized identity.
func RecordHooks(fields map[string]string) records.Hooks {
	key, _ := recordKey(fields)
	return recordLinks[key]
}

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

// FreezeRecord returns the provider's wire order without changing the canonical identity.
func (ref *KnowledgeReference) FreezeRecord() (*KnowledgeReference, error) {
	if ref == nil || ref.Record == "" || len(recordLinks) == 0 {
		return ref, nil
	}
	var fields map[string]string
	if err := json.Unmarshal([]byte(ref.Record), &fields); err != nil {
		return nil, host.ErrInvalid
	}
	encode := RecordHooks(fields).Encode
	if encode == nil {
		return ref, nil
	}
	ordered, err := encode(maps.Clone(fields))
	if err != nil {
		return nil, err
	}
	var actual map[string]string
	if json.Unmarshal(ordered, &actual) != nil || !maps.Equal(fields, actual) {
		return nil, host.ErrInvalid
	}
	return &KnowledgeReference{Record: string(ordered)}, nil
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
	key, err := recordKey(fields)
	if err != nil {
		return nil, "", err
	}
	resolve := recordContexts[key]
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
	raw, err := json.Marshal(references)
	if err != nil {
		return nil
	}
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
