package agentfs

import (
	"context"
	"strings"
	"testing"

	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

func TestWorkspaceEditReusesAndRecoversAnchors(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = SpaceRoot + "/anchors.txt"
	space := Namespace{Store: store, Account: "one"}
	files := (Files{Store: store, Account: "one", Cwd: "local:///mnt/space"}).Tools()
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
	storage := Files{Store: store, Account: "one", Cwd: "local:///mnt/space"}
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
