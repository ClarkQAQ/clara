package history

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
)

func TestFrozenRecord(t *testing.T) {
	savedContexts, savedLinks := recordContexts, recordLinks
	defer func() { recordContexts, recordLinks = savedContexts, savedLinks }()
	recordContexts, recordLinks = nil, nil
	ctx := t.Context()
	var ref KnowledgeReference
	if err := json.Unmarshal([]byte(`{"kind":"card","recordId":"a"}`), &ref); err != nil {
		t.Fatal(err)
	}
	current, err := ConversationKnowledgeContext(&ent.Conversation{Meta: []byte(`{"context":{"kind":"record","reference":{"recordId":"a","kind":"card"}}}`)})
	if err != nil || current == nil || *current != ref {
		t.Fatalf("%+v %v", current, err)
	}
	if _, _, err := ref.ResolveRecord(ctx, nil, "one"); err == nil {
		t.Fatal("missing module")
	}
	recordContexts = map[string]contextResolver{"recordId": func(ctx context.Context, _ *ent.Client, account string, fields map[string]string) (string, error) {
		if account != "one" {
			return "", fs.ErrPermission
		}
		return fields["kind"] + " " + fields["recordId"], nil
	}}
	raw, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeKnowledgeContext(raw)
	if err != nil || restored == nil || *restored != ref {
		t.Fatal(err)
	}
	if _, prompt, err := restored.ResolveRecord(ctx, nil, "one"); err != nil || prompt != "card a" {
		t.Fatal(prompt, err)
	}
	if _, _, err := restored.ResolveRecord(ctx, nil, "two"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := DecodeKnowledgeContext([]byte(`{"pageId":"a","recordId":"b"}`)); err == nil {
		t.Fatal("multiple targets")
	}
	if r, err := DecodeKnowledgeContext([]byte("{}")); err != nil || r != nil {
		t.Fatal("clear")
	}
}

func InstallCardProvider(t *testing.T, resolve contextResolver, link func(context.Context, *ent.Tx, *ent.Conversation, *ent.Submission, map[string]string) error) {
	t.Helper()
	savedContexts, savedLinks := recordContexts, recordLinks
	t.Cleanup(func() { recordContexts, recordLinks = savedContexts, savedLinks })
	recordContexts = map[string]contextResolver{"recordId": resolve}
	hooks := recordHooks{
		Decode: func(kind string, raw json.RawMessage) (map[string]string, error) {
			if kind != "card" {
				return nil, nil
			}
			var fields map[string]string
			err := json.Unmarshal(raw, &fields)
			return fields, err
		},
		Encode: func(fields map[string]string) (json.RawMessage, error) {
			return json.Marshal(struct {
				ID   string `json:"recordId"`
				Kind string `json:"kind"`
			}{fields["recordId"], fields["kind"]})
		},
		Link: link,
	}
	recordLinks = map[string]recordHooks{"recordId": hooks}
}

func TestLegacyRecordCodec(t *testing.T) {
	resolve := func(context.Context, *ent.Client, string, map[string]string) (string, error) { return "", nil }
	InstallCardProvider(t, resolve, nil)
	legacy := &ent.Conversation{Meta: []byte(`{"context":{"kind":"card","recordId":"a"}}`)}
	current, err := ConversationKnowledgeContext(legacy)
	if err != nil || current == nil {
		t.Fatal(current, err)
	}
	frozen, err := current.FreezeRecord()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(frozen)
	if err != nil || string(raw) != `{"recordId":"a","kind":"card"}` {
		t.Fatalf("receipt changed: %s %v", raw, err)
	}
	restored, err := DecodeKnowledgeContext(raw)
	if err != nil || restored == nil || *restored != *current {
		t.Fatal(restored, err)
	}
	unrelated := &ent.Conversation{Meta: []byte(`{"context":{"kind":"other","recordId":{}}}`)}
	if ref, err := ConversationKnowledgeContext(unrelated); err != nil || ref != nil {
		t.Fatal("interpreted unrelated context", ref, err)
	}
	if _, err := ConversationKnowledgeContext(&ent.Conversation{Meta: []byte(`{"context":{"kind":"card"}}`)}); err == nil {
		t.Fatal("missing record identity")
	}
	incomplete := KnowledgeReference{Record: `{"recordId":"a","kind":"card","scope":"team"}`}
	if _, err := incomplete.FreezeRecord(); err == nil {
		t.Fatal("encoder discarded an identity field")
	}
	recordContexts = nil
	if ref, err := ConversationKnowledgeContext(legacy); err != nil || ref != nil {
		t.Fatal("inactive provider decoded legacy data", ref, err)
	}
	if _, _, err := restored.ResolveRecord(t.Context(), nil, "one"); err == nil {
		t.Fatal("inactive provider authorized frozen data")
	}
	recordContexts = map[string]contextResolver{"recordId": resolve}
	reinstalled, err := ConversationKnowledgeContext(legacy)
	if err != nil || reinstalled == nil || *reinstalled != *current {
		t.Fatal("reinstall lost metadata", reinstalled, err)
	}
}
