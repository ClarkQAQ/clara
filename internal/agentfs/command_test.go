package agentfs

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/testutil"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

func workspaceStore(t *testing.T) (*blob.Store, string) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	database, err := db.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	store, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return store, cfg.DataRoot
}

func invoke(t *testing.T, command tool.Tool, input any) tool.Result {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := command.Run(t.Context(), model.ToolCall{Input: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestBashPersistsToAccountFiles(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	if err := store.Write(ctx, "one", "/.agents/skills/demo/SKILL.md", []byte("hello"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/tmp/persistent.txt", []byte("account storage"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	shell := CommandTool(store, nil, "one", func() string { return "local:///" }, false)
	files := tool.NewFiles(Files{Store: store, Account: "one"}, nil)
	result := invoke(t, shell, Command{Script: `which cat >/dev/null &&
		mkdir -p /output &&
		cat /.agents/skills/demo/SKILL.md > /output/response.txt &&
		echo " world" >> /output/response.txt &&
		cat /output/response.txt &&
		test ! -e /tmp/persistent.txt &&
		echo ephemeral > /tmp/shell-only.txt &&
		cat /tmp/shell-only.txt`})
	if result.IsError || result.Content != "Exit 0\nhello world\nephemeral\n" {
		t.Fatalf("command: %+v", result)
	}
	read := invoke(t, files.Read(), map[string]any{"path": "local:///output/response.txt"})
	if read.IsError || read.Content != "hello world" {
		t.Fatalf("file tool: %+v", read)
	}
	if write := invoke(t, files.Write(), map[string]any{"path": "/root-note.txt", "content": "from file tool"}); write.IsError {
		t.Fatal(write.Content)
	}
	result = invoke(t, shell, Command{Script: `test ! -e /tmp/shell-only.txt &&
		cat /root-note.txt && printf '\n' && ls -1 /`})
	lines := strings.Split(result.Content, "\n")
	tmpEntries := 0
	for _, line := range lines {
		if line == "tmp" {
			tmpEntries++
		}
	}
	if result.IsError || len(lines) < 2 || lines[0] != "Exit 0" || lines[1] != "from file tool" ||
		!slices.Contains(lines, "root-note.txt") || !slices.Contains(lines, "output") || tmpEntries != 1 {
		t.Fatalf("root listing: %q", result.Content)
	}
	long := invoke(t, shell, Command{Script: "ls -la /"})
	if long.IsError || !strings.HasPrefix(long.Content, "Exit 0\n") ||
		!strings.Contains(long.Content, " .agents\n") || !strings.Contains(long.Content, " root-note.txt\n") {
		t.Fatalf("long root listing: %q", long.Content)
	}
	if _, err := store.Read(ctx, "two", "/output/response.txt"); err != fs.ErrNotExist {
		t.Fatalf("cross-account read: %v", err)
	}
}

func TestBashChecksActualSandboxCommands(t *testing.T) {
	store, _ := workspaceStore(t)
	shell := CommandTool(store, nil, "one", func() string { return "local:///" }, false)
	for _, test := range []struct {
		script string
		want   []string
	}{
		{script: `which rg jq yq`, want: []string{"Exit 0\n", "/bin/rg\n", "/bin/jq\n", "/bin/yq\n"}},
		{script: `which git go python3 node npm`, want: []string{"Exit 1\n"}},
		{script: `git --version`, want: []string{"Exit 127\n", "command not found"}},
		{script: `sqlite3 :memory: 'select 1'`, want: []string{"Exit 1\n", "sqlite3 not enabled"}},
		{script: `curl https://example.invalid`, want: []string{"Exit 2\n", "network disabled"}},
		{script: `printf '<p>offline conversion</p>' | html-to-markdown`, want: []string{"Exit 0\n", "offline conversion"}},
	} {
		t.Run(test.script, func(t *testing.T) {
			result := invoke(t, shell, Command{Script: test.script})
			if result.IsError || !strings.HasPrefix(result.Content, test.want[0]) {
				t.Fatalf("command result: %+v", result)
			}
			for _, expected := range test.want[1:] {
				if !strings.Contains(result.Content, expected) {
					t.Errorf("command result missing %q: %+v", expected, result)
				}
			}
		})
	}
}

func TestProjectWorkspaceScopeForFileAndShellTools(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	root := ProjectRoot("private")
	for name, body := range map[string]string{
		"/secret.txt":                   "account file",
		ProjectRoot("other") + "/x.txt": "other project",
		root + "/uploads/input.txt":     "project attachment",
	} {
		if err := store.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	files := Files{Store: store, Account: "one", LocalRoot: root, Cwd: "local:///"}.Tools()
	read := invoke(t, files.Read(), map[string]any{"path": "local:///uploads/input.txt"})
	if read.IsError || read.Content != "project attachment" {
		t.Fatalf("project attachment unreadable: %+v", read)
	}
	for _, name := range []string{"/secret.txt", "/../../secret.txt", ProjectRoot("other") + "/x.txt"} {
		if read := invoke(t, files.Read(), map[string]any{"path": name}); !read.IsError {
			t.Fatalf("project file tool escaped root at %q", name)
		}
	}
	shell := CommandToolInWorkspace(store, nil, "one", root, func() string { return "local:///" }, false)
	result := invoke(t, shell, Command{Script: `test ! -e /secret.txt &&
		test ! -e /.agents/projects/other/x.txt &&
		cat /uploads/input.txt > /saved.txt &&
		cat /saved.txt`})
	if result.IsError || result.Content != "Exit 0\nproject attachment" {
		t.Fatalf("project shell: %+v", result)
	}
	if _, err := store.Read(ctx, "one", "/saved.txt"); err != fs.ErrNotExist {
		t.Fatalf("project shell wrote to account root: %v", err)
	}
	if body, err := store.Read(ctx, "one", root+"/saved.txt"); err != nil || string(body) != "project attachment" {
		t.Fatalf("project shell did not persist its file: %q, %v", body, err)
	}
}

func TestLocalFileToolsWithAndWithoutRules(t *testing.T) {
	for _, withRules := range []bool{false, true} {
		t.Run(fmt.Sprintf("rules=%t", withRules), func(t *testing.T) {
			store, root := workspaceStore(t)
			ctx := t.Context()
			files := tool.NewFiles(Files{Store: store, Account: "one", Cwd: "local:///project"}, nil)
			path := map[string]any{"path": "notes/message.txt"}
			write := map[string]any{"path": "notes/message.txt", "content": "original\n"}
			if withRules {
				if err := store.Write(ctx, "one", "/AGENTS.md", []byte("Root rules"), 0600, true, false); err != nil {
					t.Fatal(err)
				}
				if err := store.Write(ctx, "one", "/project/AGENTS.override.md", []byte("Project rules"), 0600, true, false); err != nil {
					t.Fatal(err)
				}
				blocked := invoke(t, files.Write(), write)
				if !blocked.IsError || !strings.Contains(blocked.Content, "Read the applicable project instructions") {
					t.Fatalf("rules not enforced: %+v", blocked)
				}
				rules := invoke(t, files.Instructions(), path)
				if rules.IsError || !strings.Contains(rules.Content, "Root rules") || !strings.Contains(rules.Content, "Project rules") {
					t.Fatalf("rules lookup: %+v", rules)
				}
			}
			if created := invoke(t, files.Write(), write); created.IsError {
				t.Fatal(created.Content)
			}
			conflict := invoke(t, files.Write(), write)
			if !conflict.IsError || !strings.Contains(conflict.Content, "anchored=true") {
				t.Fatalf("write conflict: %+v", conflict)
			}
			read := invoke(t, files.Read(), map[string]any{"path": "notes/message.txt", "anchored": true})
			header, _, _ := strings.Cut(read.Content, "\n")
			if read.IsError || !strings.HasPrefix(header, "[/project/notes/message.txt#") {
				t.Fatalf("anchored read: %+v", read)
			}
			edit := invoke(t, files.Edit(), map[string]any{"input": header + "\nPUT 1.=1:\n+edited"})
			if edit.IsError {
				t.Fatal(edit.Content)
			}
			read = invoke(t, files.Read(), path)
			if read.IsError || !strings.HasPrefix(read.Content, "edited") {
				t.Fatalf("edited read: %+v", read)
			}
			if withRules {
				digest := fmt.Sprintf("%x", sha256.Sum256([]byte("Root rules")))
				if err := os.Remove(filepath.Join(root, "blobs", digest[:2], digest[2:])); err != nil {
					t.Fatal(err)
				}
				_, err := files.Read().Run(ctx, model.ToolCall{Input: `{"path":"notes/message.txt"}`})
				if err == nil || !strings.Contains(err.Error(), "stored content missing") {
					t.Fatalf("lost rule content was treated as an absent rule: %v", err)
				}
			}
		})
	}
}

func TestWorkspaceURIs(t *testing.T) {
	tests := []struct{ value, cwd, want string }{
		{"out.txt", "local:///files", "local:///files/out.txt"},
		{"ssh://linux/srv", "local:///", "ssh://linux/srv"},
		{"sftp://linux/a%20b", "", "sftp://linux/a%20b"},
	}
	for _, test := range tests {
		value, err := Resolve(test.value, test.cwd)
		if err != nil || value.String() != test.want {
			t.Fatalf("%q => %s (%v)", test.value, value.String(), err)
		}
	}
	for _, input := range []string{"local://host/a", "local:///../b", "sftp://user@box/path", "ssh://box:99/path", "ssh://box/path#fragment"} {
		if _, err := Resolve(input, ""); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}
