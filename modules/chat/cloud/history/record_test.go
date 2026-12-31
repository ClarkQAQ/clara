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
	saved := recordContexts
	defer func() { recordContexts = saved }()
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
