package code

import (
	"fmt"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/files"
	"clara/pkg/util/id"
)

func TestResumeOutputAndLongHistory(t *testing.T) {
	home, ctx := t.TempDir(), t.Context()
	store := New(home, Meta{Project: "/test"})
	text := strings.Repeat("结果", 100000) + "尾部"
	ref, err := store.Put(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	state := core.State{ID: id.New("session"), Revision: 1, Messages: []model.Message{model.NewUserMessage(ref)}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(home, state.ID, "/test")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	recovered, err := reopened.Load(ctx, state.ID)
	if err != nil || len(recovered.Messages) != 1 || Text(recovered.Messages[0]) != ref {
		t.Fatalf("lost cursor: %v", err)
	}
	ctx = core.WithToolLimits(ctx, core.ToolLimits{Store: reopened, OutputBytes: 100})
	page, err := new(files.Files).Read().Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"ref":%q,"byte_offset":%d}`, ref, len(text)-len("尾部"))})
	if err != nil || page.Content != "尾部" {
		t.Fatalf("output tail: %q %v", page.Content, err)
	}
	if err := AppendInputHistory(ctx, home, InputHistoryEntry{SessionID: state.ID, Text: text}); err != nil {
		t.Fatal(err)
	}
	history, err := ReadInputHistory(home)
	if err != nil || len(history) != 1 || history[0].Text != text {
		t.Errorf("lost history: %v", err)
	}
}
