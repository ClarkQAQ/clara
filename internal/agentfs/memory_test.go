package agentfs

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"clara/internal/blob"
	corefs "clara/pkg/tool/fs"
)

func TestMemoryMountsAndProjectRules(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	account := "one"
	options := WorkspaceOptions{ProjectID: "group-test"}
	const rulesPath = "/mnt/project/AGENTS.md"
	if err := store.Mkdir(ctx, account, "/project", 0755, false); err != nil {
		t.Fatal(err)
	}
	namespace := Namespace{Store: store, Account: account, Root: "/project", WorkspaceOptions: options}
	if err := namespace.Write(ctx, MemoryPath, []byte("important-memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := namespace.Write(ctx, rulesPath, []byte("own-project-rule"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if body, err := namespace.Read(ctx, MemoryPath); err != nil || string(body) != "important-memory" {
		t.Fatalf("%s: %q, %v", MemoryPath, body, err)
	}
	for _, alias := range []string{"/.agents/MEMORY.md", MountRoot + "/.agents/MEMORY.md"} {
		if _, err := namespace.Read(ctx, alias); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("removed memory alias %s: %v", alias, err)
		}
	}
	files := Files{Store: store, Account: account, LocalRoot: "/project", WorkspaceOptions: options}.Tools()
	for _, tool := range []struct {
		name, field string
	}{
		{"read", "path"}, {"edit", "path"}, {"write", "path"},
	} {
		for _, item := range files.All() {
			if info := item.Info(); info.Name == tool.name {
				property, _ := info.Parameters[tool.field].(map[string]any)
				if text, _ := property["description"].(string); !strings.Contains(text, "local://"+rulesPath) {
					t.Errorf("tool %s does not describe project path: %v", tool.name, property)
				}
			}
		}
	}
	read := invoke(t, files.Read(), map[string]any{"path": rulesPath})
	if read.IsError || read.ScriptValue != "own-project-rule" {
		t.Fatal(read.Content)
	}
	edit := invoke(t, files.Edit(), map[string]any{"path": rulesPath, "edits": []map[string]string{{"oldText": "own-project-rule", "newText": "updated-project-rule"}}})
	if edit.IsError {
		t.Fatal(edit.Content)
	}
	rules := invoke(t, files.Instructions(), map[string]string{"path": "/mnt/project/new.txt"})
	if rules.IsError || !strings.Contains(rules.Content, "updated-project-rule") {
		t.Fatalf("project rules from fs_instructions: %+v", rules)
	}

	shell := CommandToolWithNamespace(namespace, nil, func() string { return DefaultCwd }, CommandOptions{})
	result := invoke(t, shell, Command{Script: `printf '%s\n' '---' 'type: memory' '---' 'needle-text' > /mnt/project/note.md && cat /mnt/project/AGENTS.md`})
	if result.IsError || !strings.HasPrefix(result.Content, "Exit 0\nupdated-project-rule") {
		t.Fatalf("shell: %+v", result)
	}
	hits, _ := searchToolPage(t, Files{Store: store, Account: account}, searchInput{Type: "memory"})
	if len(hits) != 1 || hits[0].Path != "local:///mnt/project/note.md" {
		t.Fatalf("memory not indexed: %+v", hits)
	}
	private := Files{Store: store, Account: account, WorkspaceOptions: WorkspaceOptions{HideMemory: true}}
	if _, err := private.ReadFile(ctx, corefs.Path(MemoryPath), 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("exposed private memory: %v", err)
	}
	if _, err := private.ReadFile(ctx, "/mnt/project/note.md", 0); err != nil {
		t.Fatalf("ordinary file hidden: %v", err)
	}
	if err := store.Write(ctx, account, "/other.txt", []byte("outside"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if b, err := namespace.Read(ctx, "/mnt/other.txt"); err != nil || string(b) != "outside" {
		t.Fatalf("outside file: %s %v", b, err)
	}
	if err := namespace.Write(ctx, "/mnt/other.txt", []byte("mutation"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("outside mutation: %v", err)
	}
}

func TestMemoryBashDoesNotOverwriteConcurrentEdit(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	namespace := Namespace{Store: store, Account: "one"}
	shell := BashFS{Namespace: namespace, Context: ctx}
	if err := namespace.Write(ctx, MemoryPath, []byte("old"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	file, err := shell.OpenFile(MemoryPath, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("from Bash")); err != nil {
		t.Fatal(err)
	}
	if err := namespace.Write(ctx, MemoryPath, []byte("from another editor"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("Bash overwrote a newer revision: %v", err)
	}
	if body, err := namespace.Read(ctx, MemoryPath); err != nil || string(body) != "from another editor" {
		t.Fatalf("unexpected file after conflict: %q, %v", body, err)
	}
}
