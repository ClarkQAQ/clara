package history

import (
	"encoding/json"
	"strings"
)

type KnowledgeReference struct {
	PageID string `json:"pageId,omitempty"`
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
	validID := func(value string) bool {
		return len(value) <= 128 && !strings.ContainsAny(value, "/\\?# \t\r\n\x00")
	}
	return ref.PageID != "" && validID(ref.PageID)
}
