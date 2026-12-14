package agentfs

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"

	"clara/internal/blob"
)

func TestHomeGreetingsMount(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	resident := Namespace{Store: store, Account: "one", WorkspaceOptions: WorkspaceOptions{ShowHomeGreetings: true}}
	containsGreetings := func(namespace Namespace) bool {
		t.Helper()
		entries, err := namespace.List(ctx, MountRoot)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(entries, func(entry blob.Entry) bool { return entry.Path == HomeGreetingsPath })
	}
	if containsGreetings(resident) {
		t.Fatal("missing greetings appeared in the mount listing")
	}

	home := BashFS{Namespace: resident, Context: ctx}
	command := CommandToolWithNamespace(resident, nil, func() string { return DefaultCwd }, CommandOptions{})
	result := invoke(t, command, Command{Script: "printf 'Hello\\n' > " + HomeGreetingsPath + " && cat " + HomeGreetingsPath})
	if result.IsError || result.Content != "Exit 0\nHello\n" {
		t.Fatalf("shell write and read failed: %+v", result)
	}
	if !containsGreetings(resident) {
		t.Fatal("shell-created greeting file is missing from the mount listing")
	}
	for _, namespace := range []Namespace{
		{Store: store, Account: "one"},
		{Store: store, Account: "two", WorkspaceOptions: resident.WorkspaceOptions},
	} {
		if containsGreetings(namespace) {
			t.Fatalf("unexpected greeting mount for %+v", namespace.WorkspaceOptions)
		}
		if _, err := namespace.Read(ctx, HomeGreetingsPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("greetings were exposed to a different workspace: %v", err)
		}
	}

	handle, err := home.OpenFile(HomeGreetingsPath, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Write([]byte("Stale greeting\n")); err != nil {
		t.Fatal(err)
	}
	if err := resident.Write(ctx, HomeGreetingsPath, []byte("Current greeting\n"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("shell overwrote a newer greeting: %v", err)
	}

	files := Files{Store: store, Account: resident.Account, WorkspaceOptions: resident.WorkspaceOptions}.Tools()
	result = invoke(t, files.Remove(), map[string]string{"path": "local://" + HomeGreetingsPath})
	if result.IsError || containsGreetings(resident) {
		t.Fatalf("file tool could not delete the greeting mount: %+v", result)
	}
	if _, err := resident.Read(ctx, HomeGreetingsPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("reading through the mount restored the greeting file: %v", err)
	}
}
