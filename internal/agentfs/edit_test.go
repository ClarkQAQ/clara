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

func TestWorkspaceEditReusesAndRecoversAnchors(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = MountRoot + "/anchors.txt"
	space := Namespace{Store: store, Account: "one"}
	files := (Files{Store: store, Account: "one", Cwd: "local:///mnt"}).Tools()
	middle := strings.Repeat("middle\n", 20)
	if err := space.Write(ctx, name, []byte("first\n"+middle+"last\n"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	header := func(output string) string {
		t.Helper()
		for line := range strings.SplitSeq(output, "\n") {
			if strings.HasPrefix(line, "["+name+"#") && strings.HasSuffix(line, "]") {
				return line
			}
		}
		t.Fatalf("missing workspace snapshot header: %q", output)
		return ""
	}
	first := invoke(t, files.Read(), map[string]any{"path": "anchors.txt", "anchored": true, "offset": 1, "limit": 1})
	last := invoke(t, files.Read(), map[string]any{"path": name, "anchored": true, "offset": 22, "limit": 1})
	if first.IsError || last.IsError || header(first.Content) != header(last.Content) {
		t.Fatalf("workspace reads did not share the same snapshot: %+v %+v", first, last)
	}
	insert := invoke(t, files.Edit(), map[string]string{"input": header(first.Content) + "\nPUT >1:\n+added"})
	if insert.IsError || !strings.Contains(insert.Content, "Previously read lines 22-22 are now 23-23.") {
		t.Fatalf("workspace edit did not return the shifted line: %+v", insert)
	}
	updated := invoke(t, files.Edit(), map[string]string{"input": header(insert.Content) + "\nPUT 23.=23:\n+updated"})
	if updated.IsError || !strings.Contains(updated.Content, "\n23:updated") {
		t.Fatalf("workspace edit did not accept the shifted line: %+v", updated)
	}
	external := "external\nadded\n" + middle + "updated\n"
	if err := space.Write(ctx, name, []byte(external), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	const replacement = "\nPUT 1.=1:\n+retried"
	conflict := invoke(t, files.Edit(), map[string]string{"input": header(updated.Content) + replacement})
	if !conflict.IsError || !strings.Contains(conflict.Content, "\n1:external") {
		t.Fatalf("workspace conflict did not return the current snapshot: %+v", conflict)
	}
	if untouched, err := space.Read(ctx, name); err != nil || string(untouched) != external {
		t.Fatalf("conflicting edit changed the workspace: %q, %v", untouched, err)
	}
	if retried := invoke(t, files.Edit(), map[string]string{"input": header(conflict.Content) + replacement}); retried.IsError {
		t.Fatal(retried.Content)
	}
	if body, err := space.Read(ctx, name); err != nil || string(body) != "retried\nadded\n"+middle+"updated\n" {
		t.Fatalf("unexpected final workspace body: %q, %v", body, err)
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
	}}, nil)}
	read := invoke(t, files.Read(), map[string]any{"path": name, "anchored": true})
	if read.IsError {
		t.Fatal(read.Content)
	}
	header, _, _ := strings.Cut(read.Content, "\n")
	edit := invoke(t, files.Edit(), map[string]string{"input": header + "\nPUT 1.=1:\n+lost edit"})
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
	read := invoke(t, tools.Read(), map[string]any{"path": name, "anchored": true})
	header, _, _ := strings.Cut(read.Content, "\n")
	if result := invoke(t, tools.Edit(), map[string]string{"input": header + "\nPUT 5.=5:\n+📚new text"}); result.IsError {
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
