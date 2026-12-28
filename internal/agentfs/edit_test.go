package agentfs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"clara/internal/blob"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

func TestScriptChecksTheRevisionItRead(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = "/mnt/notes/release.md"
	space := Namespace{Store: store, Account: "one"}
	shell := BashFS{Context: ctx, Namespace: space, versions: new(sync.Map)}
	if err := space.Write(ctx, name, []byte("old"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := shell.ReadFile(name); err != nil {
		t.Fatal(err)
	}
	if err := space.Write(ctx, name, []byte("user"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := shell.WriteFile(name, []byte("stale script"), 0600); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale script write returned %v", err)
	}
	redirect, err := shell.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := redirect.Close(); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale shell redirection returned %v", err)
	}
	if latest, err := shell.ReadFile(name); err != nil || string(latest) != "user" {
		t.Fatalf("user update lost: %q, %v", latest, err)
	}
	if err := shell.WriteFile(name, []byte("reviewed"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceEditUsesLatestContent(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = MountRoot + "/notes.txt"
	space := Namespace{Store: store, Account: "one"}
	files := (Files{Store: store, Account: "one", Cwd: "local:///mnt"}).Tools()
	if err := space.Write(ctx, name, []byte("first\nmiddle\nlast\n"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	first := invoke(t, files.Read(), map[string]any{"path": "notes.txt", "offset": 1, "limit": 1})
	if first.IsError || first.ScriptValue != "first" || !strings.Contains(first.ScriptDiagnostic, "offset=2") {
		t.Fatalf("expected the first line: %+v", first)
	}
	if err := space.Write(ctx, name, []byte("first\nexternal\nlast\n"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	replacements := []map[string]string{{"oldText": "first", "newText": "first\nadded"}, {"oldText": "middle", "newText": "updated"}}
	input := map[string]any{"path": name, "edits": replacements}
	if conflict := invoke(t, files.Edit(), input); !conflict.IsError || !strings.Contains(conflict.Content, "edits[1]") {
		t.Fatalf("expected conflict: %+v", conflict)
	}
	if untouched, err := space.Read(ctx, name); err != nil || string(untouched) != "first\nexternal\nlast\n" {
		t.Fatalf("changed on conflict: %q, %v", untouched, err)
	}
	replacements[1]["oldText"] = "last"
	if result := invoke(t, files.Edit(), input); result.IsError {
		t.Fatal(result.Content)
	}
	if body, err := space.Read(ctx, name); err != nil || string(body) != "first\nadded\nexternal\nupdated\n" {
		t.Fatalf("changed unrelated text: %q, %v", body, err)
	}
}

func TestWorkspaceEditChecksRevisionAtWrite(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = MemoryPath
	space := Namespace{Store: store, Account: "one"}
	storage := Files{Store: store, Account: "one", Cwd: "local:///mnt"}
	if err := space.Write(ctx, name, []byte("first\n"), 0600, true, true); err != nil {
		t.Fatal(err)
	}
	files := fileTools{storage: storage, Files: tool.NewFiles(concurrentEditFS{Files: storage, beforeWrite: func(ctx context.Context) error {
		return space.Write(ctx, name, []byte("concurrent change\n"), 0600, false, true)
	}})}
	read := invoke(t, files.Read(), map[string]any{"path": name})
	if read.IsError {
		t.Fatal(read.Content)
	}
	edit := invoke(t, files.Edit(), map[string]any{"path": name, "edits": []map[string]string{{"oldText": "first", "newText": "lost edit"}}})
	if !edit.IsError || !strings.Contains(edit.Content, "file changed after it was read") {
		t.Fatalf("write accepted a stale revision: %+v", edit)
	}
	if body, err := space.Read(ctx, name); err != nil || string(body) != "concurrent change\n" {
		t.Fatalf("stale edit overwrote concurrent workspace content: %q, %v", body, err)
	}
}

type concurrentEditFS struct {
	Files
	beforeWrite func(context.Context) error
}

func (f concurrentEditFS) WriteFile(ctx context.Context, name corefs.Path, body []byte, options corefs.WriteOptions) (corefs.Entry, error) {
	if err := f.beforeWrite(ctx); err != nil {
		return corefs.Entry{}, err
	}
	return f.Files.WriteFile(ctx, name, body, options)
}

type editObserver func(context.Context, string, string, string, uint32, uint32) (func(), error)

func (watch editObserver) BeginAgentEdit(ctx context.Context, account, id, name string, start, end uint32) (func(), error) {
	return watch(ctx, account, id, name, start, end)
}

func TestAgentEditReportsUTF16AndChecksConcurrentWrites(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const physical = "/note.md"
	const name = "/mnt/note.md"
	const initial = "---\ntype: page\ntitle: note\n---\n📚old text\n"
	if err := store.Write(ctx, "one", physical, []byte(initial), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	before, err := store.Stat(ctx, "one", physical)
	if err != nil {
		t.Fatal(err)
	}
	var opened, finished int
	watch := editObserver(func(ctx context.Context, actor, id, agent string, start, end uint32) (func(), error) {
		opened++
		if actor != "one" || id != before.ID || agent != "Agent" {
			t.Fatalf("wrong edit target %s/%s %s", actor, id, agent)
		}
		if opened == 1 {
			prefix := uint32(strings.Index(initial, "📚") + 2)
			if start != prefix || end != prefix+3 {
				t.Fatalf("edit range %d..%d, expected %d..%d", start, end, prefix, prefix+3)
			}
		} else {
			if err := store.Write(ctx, actor, physical, []byte("user update"), 0600, false, true); err != nil {
				return nil, err
			}
		}
		return func() { finished++ }, nil
	})
	files := Files{Store: store, Account: "one", WorkspaceOptions: WorkspaceOptions{Collaboration: watch, AgentName: "Agent"}}
	tools := files.Tools()
	if result := invoke(t, tools.Edit(), map[string]any{"path": name, "edits": []map[string]string{{"oldText": "old", "newText": "new"}}}); result.IsError {
		t.Fatal(result.Content)
	}
	if err := files.namespace().Write(ctx, name, []byte("blind overwrite"), 0600, false, true); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("concurrent overwrite: %v", err)
	}
	if opened != 2 || finished != 2 {
		t.Fatalf("agent activities opened %d, closed %d", opened, finished)
	}
	if current, err := store.Read(ctx, "one", physical); err != nil || string(current) != "user update" {
		t.Fatalf("concurrent update lost: %s, %v", current, err)
	}
}
