package agentfs

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
	corefs "clara-code/pkg/tool/fs"
)

func TestMemoryMountsAndProjectRules(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	account := "one"
	options := WorkspaceOptions{ProjectID: "group-test"}
	namespace := Namespace{Store: store, Account: account, WorkspaceOptions: options}
	if err := namespace.Write(ctx, MemoryPath, []byte("important-memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := namespace.Write(ctx, ProjectInstructionsPath, []byte("own-project-rule"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{MemoryPath, legacyMemoryPath, SpaceRoot + legacyMemoryPath} {
		if body, err := namespace.Read(ctx, alias); err != nil || string(body) != "important-memory" {
			t.Fatalf("%s: %q, %v", alias, body, err)
		}
	}
	files := Files{Store: store, Account: account, WorkspaceOptions: options}.Tools()
	for _, tool := range []struct {
		name, field string
	}{
		{"read", "path"}, {"edit", "input"}, {"write", "path"},
	} {
		for _, item := range files.All() {
			if info := item.Info(); info.Name == tool.name {
				property, _ := info.Parameters[tool.field].(map[string]any)
				if text, _ := property["description"].(string); !strings.Contains(text, "local://"+ProjectInstructionsPath) {
					t.Errorf("tool %s does not describe project path: %v", tool.name, property)
				}
			}
		}
	}
	read := invoke(t, files.Read(), map[string]any{"path": ProjectInstructionsPath, "anchored": true})
	header, _, _ := strings.Cut(read.Content, "\n")
	edit := invoke(t, files.Edit(), map[string]any{"input": header + "\nPUT 1.=1:\n+updated-project-rule"})
	if edit.IsError {
		t.Fatal(edit.Content)
	}
	rules := invoke(t, files.Instructions(), map[string]string{"path": SpaceRoot + "/new.txt"})
	if rules.IsError || !strings.Contains(rules.Content, "updated-project-rule") {
		t.Fatalf("project rules from fs_instructions: %+v", rules)
	}

	shell := CommandToolWithNamespace(namespace, nil, func() string { return DefaultCwd }, false)
	result := invoke(t, shell, Command{Script: `mkdir -p /mnt/index/notes && printf '一段长期记忆' > /mnt/index/notes/note.md && cat /mnt/project/AGENTS.md`})
	if result.IsError || !strings.HasPrefix(result.Content, "Exit 0\nupdated-project-rule") {
		t.Fatalf("shell could not write memory or read project rules: %+v", result)
	}
	page, err := store.Scope(blob.Index).SearchIndex(ctx, account, "/", "长期记忆", "")
	if err != nil || len(page.Files) != 1 || page.Files[0].Path != "/notes/note.md" {
		t.Fatalf("Bash write absent from search: %+v, %v", page, err)
	}
	if result := invoke(t, files.Write(), map[string]string{"path": IndexRoot + "/from-tool.md", "content": "文件工具写入记忆"}); result.IsError {
		t.Fatalf("agent could not write document: %+v", result)
	}
	result, err = files.Write().Run(ctx, model.ToolCall{Input: `{"path":"/mnt/index/invalid.bin","content":"not Markdown"}`})
	if err == nil && !result.IsError {
		t.Fatalf("agent could write an invalid memory file: %+v", result)
	}

	private := Files{Store: store, Account: account, WorkspaceOptions: WorkspaceOptions{HideMemory: true}}
	for _, name := range []string{MemoryPath, legacyMemoryPath, SpaceRoot + legacyMemoryPath, IndexRoot + "/notes/note.md", ProjectInstructionsPath} {
		if _, err := private.ReadFile(ctx, corefs.Path(name), 0); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("isolated file read %s: %v", name, err)
		}
	}
	privateShell := CommandToolWithNamespace(private.namespace(), nil, func() string { return DefaultCwd }, false)
	result = invoke(t, privateShell, Command{Script: `test ! -e /mnt/MEMORY.md && test ! -e /mnt/index && test ! -e /mnt/project`})
	if result.IsError || result.Content != "Exit 0\n" {
		t.Fatalf("isolated shell exposed memory: %+v", result)
	}
	isolatedProject := Namespace{Store: store, Account: account, Root: ProjectRoot(options.ProjectID), WorkspaceOptions: options}
	if body, err := isolatedProject.Read(ctx, ProjectInstructionsPath); err != nil || !strings.Contains(string(body), "updated-project-rule") {
		t.Fatalf("project with disabled workspace lost its rules: %q, %v", body, err)
	}
	for _, name := range []string{MemoryPath, IndexRoot} {
		if _, err := isolatedProject.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("isolated project exposed %s: %v", name, err)
		}
	}
	otherProject := Namespace{Store: store, Account: account, WorkspaceOptions: WorkspaceOptions{ProjectID: "other"}}
	if body, err := otherProject.Read(ctx, ProjectInstructionsPath); err != nil || len(body) != 0 {
		t.Fatalf("cross-project instructions: %q, %v", body, err)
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
