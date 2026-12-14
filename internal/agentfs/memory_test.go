package agentfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

func TestMemoryMountsAndProjectRules(t *testing.T) {
	ctx := t.Context()
	store, _, database := workspaceStoreWithDB(t)
	account := "one"
	options := WorkspaceOptions{ProjectID: "group-test"}
	for _, project := range []string{options.ProjectID, "other"} {
		if err := database.SidebarGroup.Create().SetID(project).SetAccountID(account).
			SetTitle(project).SetPosition(0).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	namespace := Namespace{Store: store, Account: account, WorkspaceOptions: options}
	if err := namespace.Write(ctx, MemoryPath, []byte("important-memory"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := namespace.Write(ctx, ProjectInstructionsPath, []byte("own-project-rule"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if body, err := namespace.Read(ctx, MemoryPath); err != nil || string(body) != "important-memory" {
		t.Fatalf("%s: %q, %v", MemoryPath, body, err)
	}
	for _, alias := range []string{"/.agents/MEMORY.md", SpaceRoot + "/.agents/MEMORY.md"} {
		if _, err := namespace.Read(ctx, alias); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("removed memory alias %s: %v", alias, err)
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

	shell := CommandToolWithNamespace(namespace, nil, func() string { return DefaultCwd }, CommandOptions{})
	result := invoke(t, shell, Command{Script: "printf '\u4e00\u6bb5\u957f\u671f\u8bb0\u5fc6' > /mnt/index/note.md && cat /mnt/project/AGENTS.md"})
	if result.IsError || !strings.HasPrefix(result.Content, "Exit 0\nupdated-project-rule") {
		t.Fatalf("shell could not write memory or read project rules: %+v", result)
	}
	page, err := store.Scope(blob.Index).SearchIndex(ctx, account, "/", "\u957f\u671f\u8bb0\u5fc6", "")
	if err != nil || len(page.Files) != 1 || page.Files[0].Path != "/note.md" {
		t.Fatalf("Bash write absent from search: %+v, %v", page, err)
	}
	if result := invoke(t, files.Write(), map[string]string{"path": IndexRoot + "/from-tool.md", "content": "\u6587\u4ef6\u5de5\u5177\u5199\u5165\u8bb0\u5fc6"}); result.IsError {
		t.Fatalf("agent could not write document: %+v", result)
	}
	for _, name := range []string{"/invalid.bin", "/notes/invalid.md"} {
		result, err := files.Write().Run(ctx, model.ToolCall{
			Input: fmt.Sprintf(`{"path":%q,"content":"invalid memory"}`, IndexRoot+name),
		})
		if err == nil && !result.IsError {
			t.Fatalf("agent could write an invalid memory file %s: %+v", name, result)
		}
	}
	if result := invoke(t, files.Mkdir(), map[string]string{"path": IndexRoot + "/notes.md"}); !result.IsError {
		t.Fatalf("agent could create a folder with a Markdown extension: %+v", result)
	}
	for _, script := range []string{"mkdir -p /mnt/index/notes.md", "printf nested > /mnt/index/notes/note.md", "mv /mnt/index/note.md /mnt/index/notes/note.md"} {
		if result := invoke(t, shell, Command{Script: script}); strings.HasPrefix(result.Content, "Exit 0") {
			t.Fatalf("Bash accepted %q: %+v", script, result)
		}
	}

	private := Files{Store: store, Account: account, WorkspaceOptions: WorkspaceOptions{HideMemory: true}}
	for _, name := range []string{MemoryPath, IndexRoot + "/note.md", ProjectInstructionsPath} {
		if _, err := private.ReadFile(ctx, corefs.Path(name), 0); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("isolated file read %s: %v", name, err)
		}
	}
	privateShell := CommandToolWithNamespace(private.namespace(), nil, func() string { return DefaultCwd }, CommandOptions{})
	result = invoke(t, privateShell, Command{Script: `test ! -e /mnt/MEMORY.md && test ! -e /mnt/index && test ! -e /mnt/project`})
	if result.IsError || result.Content != "Exit 0\n" {
		t.Fatalf("isolated shell exposed memory: %+v", result)
	}
	isolatedProject := Namespace{Store: store, Account: account, Root: "/my-project", WorkspaceOptions: options}
	if body, err := isolatedProject.Read(ctx, ProjectInstructionsPath); err != nil || !strings.Contains(string(body), "updated-project-rule") {
		t.Fatalf("project lost its rules: %q, %v", body, err)
	}
	for _, name := range []string{MemoryPath, IndexRoot} {
		if _, err := isolatedProject.Stat(ctx, name); err != nil {
			t.Errorf("project lost the independent mount %s: %v", name, err)
		}
	}
	otherProject := Namespace{Store: store, Account: account, WorkspaceOptions: WorkspaceOptions{ProjectID: "other"}}
	if body, err := otherProject.Read(ctx, ProjectInstructionsPath); err != nil || len(body) != 0 {
		t.Fatalf("cross-project instructions: %q, %v", body, err)
	}
}

func TestMemoryListUsesCursor(t *testing.T) {
	store, _ := workspaceStore(t)
	files := Files{Store: store, Account: "one"}
	namespace := files.namespace()
	for _, name := range []string{IndexRoot + "/gamma.md", IndexRoot + "/alpha.md", IndexRoot + "/beta.md", SpaceRoot + "/ordinary.md"} {
		if err := namespace.Write(t.Context(), name, []byte("body"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	readOnlyList := files.Tools().List()
	all := files.Tools().All()
	index := slices.IndexFunc(all, func(item tool.Tool) bool { return item.Info().Name == "list" })
	if index < 0 || all[index].Info().Parameters["cursor"] == nil || readOnlyList.Info().Parameters["cursor"] == nil {
		t.Fatal("missing list cursor parameter")
	}
	first := invoke(t, all[index], map[string]any{"path": "local://" + IndexRoot, "limit": 2})
	entries, cursor, _ := strings.Cut(first.Content, "\nnext_cursor: ")
	if first.IsError || entries != "local:///mnt/index/alpha.md\tfile\t4\nlocal:///mnt/index/beta.md\tfile\t4" || cursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	next := invoke(t, readOnlyList, map[string]any{"path": IndexRoot, "cursor": cursor})
	if next.IsError || next.Content != "local:///mnt/index/gamma.md\tfile\t4" {
		t.Fatalf("unexpected final page: %+v", next)
	}
	foreign := Files{Store: store, Account: "two"}
	hidden := Files{Store: store, Account: "one", WorkspaceOptions: WorkspaceOptions{HideMemory: true}}
	for _, storage := range []Files{foreign, hidden} {
		if result := invoke(t, storage.Tools().List(), map[string]any{"path": IndexRoot, "cursor": cursor}); !result.IsError {
			t.Fatalf("list accepted a cursor outside its memory scope: %+v", result)
		}
	}
	if result := invoke(t, readOnlyList, map[string]any{"path": IndexRoot, "limit": 51}); !result.IsError {
		t.Fatalf("list accepted a request above the limit: %+v", result)
	}
	if result := invoke(t, readOnlyList, map[string]any{"path": SpaceRoot, "cursor": cursor}); !result.IsError {
		t.Fatalf("list accepted a memory cursor for a different mount: %+v", result)
	}
	ordinary := invoke(t, readOnlyList, map[string]any{"path": SpaceRoot, "limit": 1})
	if ordinary.IsError || ordinary.Content != "/mnt/space/ordinary.md\tfile\t4" {
		t.Fatalf("ordinary list changed: %+v", ordinary)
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
