package agentfs

import (
	"errors"
	"io/fs"
	"slices"
	"testing"

	"clara/internal/selected/storage/cloud"
	corefs "clara/pkg/tool/fs"
)

func TestHomeGreetingsMount(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	resident := Namespace{Store: store, Account: "one", WorkspaceOptions: WorkspaceOptions{ShowHomeGreetings: true}}
	containsGreetings := func(namespace Namespace) bool {
		t.Helper()
		entries, err := namespace.List(ctx, "/")
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(entries, func(entry blob.Entry) bool { return entry.Path == HomeGreetingsPath })
	}
	if containsGreetings(resident) {
		t.Fatal("missing greetings appeared in the mount listing")
	}

	files := Files{Store: store, Account: resident.Account, WorkspaceOptions: resident.WorkspaceOptions}.Tools()
	result := invoke(t, files.Write(), map[string]string{"path": HomeGreetingsPath, "content": "Hello\n"})
	if result.IsError {
		t.Fatal(result.Content)
	}
	if !containsGreetings(resident) {
		t.Fatal("new greeting file is missing from the mount listing")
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

	body, revision, err := resident.readVersion(ctx, HomeGreetingsPath)
	if err != nil || string(body) != "Hello\n" {
		t.Fatalf("greeting read: %q, %v", body, err)
	}
	if err := resident.Write(ctx, HomeGreetingsPath, []byte("Current greeting\n"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := resident.write(ctx, HomeGreetingsPath, []byte("Stale greeting\n"), nil, corefs.WriteOptions{Mode: 0600, Overwrite: true}, revision); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("stale write replaced a newer greeting: %v", err)
	}

	result = invoke(t, files.Remove(), map[string]string{"path": "local://" + HomeGreetingsPath})
	if result.IsError || containsGreetings(resident) {
		t.Fatalf("file tool could not delete the greeting mount: %+v", result)
	}
	if _, err := resident.Read(ctx, HomeGreetingsPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("reading through the mount restored the greeting file: %v", err)
	}
}
