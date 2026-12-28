package agentfs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/internal/config"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
)

func workspaceStore(t *testing.T) (*blob.Store, string) {
	t.Helper()
	store, root, _ := workspaceStoreWithDB(t)
	return store, root
}

func workspaceStoreWithDB(t *testing.T) (*blob.Store, string, *store.Store) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
	dbConfig := store.Config{DataRoot: cfg.DataRoot}
	if os.Getenv("TEST_POSTGRES_DSN") != "" {
		dbConfig.DatabaseURL = postgresfixture.DSN(t)
	}
	database, err := store.Initialize(ctx, dbConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	store, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return store, cfg.DataRoot, database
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
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "writing", "root"); err != nil {
		t.Fatal(err)
	}
	if err := store.Scope(blob.Space).Write(ctx, "one", "/writing/demo/SKILL.md", []byte("hello"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/tmp/persistent.txt", []byte("account storage"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	files := (Files{Store: store, Account: "one"}).Tools()
	result := invoke(t, shell, map[string]string{"command": `which cat >/dev/null &&
		test "$PWD" = /mnt &&
		mkdir -p output &&
		cat /mnt/writing/demo/SKILL.md > output/response.txt &&
		echo " world" >> output/response.txt &&
		cat output/response.txt &&
		test ! -e /tmp/persistent.txt &&
		test -e /mnt/tmp/persistent.txt &&
		echo ephemeral > /tmp/shell-only.txt &&
		cat /tmp/shell-only.txt`})
	if result.IsError || result.Content != "Exit 0\nhello world\nephemeral\n" {
		t.Fatalf("command: %+v", result)
	}
	read := invoke(t, files.Read(), map[string]any{"path": "local:///mnt/output/response.txt"})
	if read.IsError || read.Content != "hello world\n" {
		t.Fatalf("file tool: %+v", read)
	}
	if write := invoke(t, files.Write(), map[string]any{"path": "/mnt/root-note.txt", "content": "from file tool"}); write.IsError {
		t.Fatal(write.Content)
	}
	result = invoke(t, shell, map[string]string{"command": `test ! -e /tmp/shell-only.txt &&
		cat /mnt/root-note.txt && printf '\n' && ls -1 /`})
	lines := strings.Split(result.Content, "\n")
	tmpEntries := 0
	for _, line := range lines {
		if line == "tmp" {
			tmpEntries++
		}
	}
	if result.IsError || len(lines) < 2 || lines[0] != "Exit 0" || lines[1] != "from file tool" ||
		slices.Contains(lines, "root-note.txt") || slices.Contains(lines, "output") || !slices.Contains(lines, "mnt") || tmpEntries != 1 {
		t.Fatalf("root listing: %q", result.Content)
	}
	long := invoke(t, shell, map[string]string{"command": "ls -la /mnt"})
	if long.IsError || !strings.HasPrefix(long.Content, "Exit 0\n") ||
		!strings.Contains(long.Content, " output\n") || !strings.Contains(long.Content, " root-note.txt\n") {
		t.Fatalf("long root listing: %q", long.Content)
	}
	if _, err := store.Read(ctx, "two", "/output/response.txt"); err != fs.ErrNotExist {
		t.Fatalf("cross-account read: %v", err)
	}
}

func TestCommandRecordsCommittedWorkspaceChanges(t *testing.T) {
	ctx := t.Context()
	blobs, _ := workspaceStore(t)
	if err := blobs.Write(ctx, "one", "/before.txt", []byte("original"), 0644, false, false); err != nil {
		t.Fatal(err)
	}
	shell := BashTool(Namespace{Store: blobs, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	for _, test := range []struct {
		name, script, exit string
		changed            bool
	}{
		{name: "read", script: "cat before.txt", exit: "0"},
		{name: "temporary mount", script: "echo temp >/tmp/heartbeat-test", exit: "0"},
		{name: "failed command", script: "cat missing.txt", exit: "1"},
		{name: "identical overwrite", script: "printf original >before.txt", exit: "0"},
		{name: "same mode", script: "chmod 644 before.txt", exit: "0"},
		{name: "changed mode", script: "chmod 600 before.txt", exit: "0", changed: true},
		{name: "real overwrite", script: "printf updated >before.txt", exit: "0", changed: true},
		{name: "write before nonzero exit", script: "echo partial >after.txt; exit 1", exit: "1", changed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			tracked, changed := store.TrackCommittedChanges(ctx)
			input, err := json.Marshal(map[string]string{"command": test.script})
			if err != nil {
				t.Fatal(err)
			}
			result, err := shell.Run(tracked, model.ToolCall{Input: string(input)})
			if err != nil || result.IsError != (test.exit != "0") || !strings.HasPrefix(result.Content, "Exit "+test.exit+"\n") {
				t.Fatalf("command = %+v, %v", result, err)
			}
			if changed.Load() != test.changed {
				t.Fatalf("committed change = %t, want %t", changed.Load(), test.changed)
			}
		})
	}
}

func TestRemoteFileWriteRecordsContentOrModeChanges(t *testing.T) {
	remote := memory.New()
	ctx := t.Context()
	const name corefs.Path = "/reference.txt"
	for _, test := range []struct {
		name, body                  string
		mode                        fs.FileMode
		overwrite, wantErr, changed bool
	}{
		{name: "create with overwrite enabled", body: "alpha", mode: 0644, overwrite: true, changed: true},
		{name: "same data", body: "alpha", mode: 0644, overwrite: true},
		{name: "failed create", body: "omega", mode: 0644, wantErr: true},
		{name: "different bytes of same size", body: "omega", mode: 0644, overwrite: true, changed: true},
		{name: "different mode", body: "omega", mode: 0600, overwrite: true, changed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			tracked, changed := store.TrackCommittedChanges(ctx)
			_, err := writeRemoteFile(tracked, remote, name, []byte(test.body), corefs.WriteOptions{Mode: test.mode, Overwrite: test.overwrite})
			if (err != nil) != test.wantErr || changed.Load() != test.changed {
				t.Fatalf("write error = %v, committed change = %t, want error = %t, change = %t", err, changed.Load(), test.wantErr, test.changed)
			}
		})
	}
}

func TestBashChangesWorkspaceDirectoryForOneCall(t *testing.T) {
	store, _ := workspaceStore(t)
	if err := store.Write(t.Context(), "one", "/demo/input.txt", []byte("from demo\n"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	cwd := DefaultCwd
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return cwd }, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `cd /mnt && cd /mnt/demo && pwd && cat input.txt`})
	if result.IsError || result.Content != "Exit 0\n/mnt/demo\nfrom demo\n" {
		t.Fatalf("changing directory in shell: %+v", result)
	}

	result = invoke(t, shell, map[string]string{"command": "pwd"})
	if result.IsError || result.Content != "Exit 0\n/mnt\n" {
		t.Fatalf("starting directory of later call: %+v", result)
	}

	cwd = "local:///mnt/demo"
	result = invoke(t, shell, map[string]string{"command": "pwd && cat input.txt"})
	if result.IsError || result.Content != "Exit 0\n/mnt/demo\nfrom demo\n" {
		t.Fatalf("starting directory after workspace change: %+v", result)
	}
}

func TestBashChecksActualSandboxCommands(t *testing.T) {
	store, _ := workspaceStore(t)
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return "local:///" }, CommandOptions{FFmpegEnabled: true})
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
			result := invoke(t, shell, map[string]string{"command": test.script})
			if result.IsError != (test.want[0] != "Exit 0\n") || !strings.HasPrefix(result.Content, test.want[0]) {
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
	root := "/private-project"
	for name, body := range map[string]string{
		"/secret.txt":               "account file",
		"/other-project/x.txt":      "other project",
		root + "/uploads/input.txt": "project attachment",
	} {
		if err := store.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	files := Files{Store: store, Account: "one", LocalRoot: root, Cwd: "local:///"}.Tools()
	read := invoke(t, files.Read(), map[string]any{"path": "local:///mnt/uploads/input.txt"})
	if read.IsError || read.Content != "project attachment" {
		t.Fatalf("project attachment unreadable: %+v", read)
	}
	for _, name := range []string{"/secret.txt", "/../../secret.txt", "/other-project/x.txt"} {
		if read := invoke(t, files.Read(), map[string]any{"path": name}); !read.IsError {
			t.Fatalf("project file tool escaped root at %q", name)
		}
	}
	shell := BashTool(Namespace{Store: store, Account: "one", Root: root}, nil, func() string { return "local:///" }, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `test ! -e /secret.txt &&
		test ! -e /other-project/x.txt &&
		cat /mnt/uploads/input.txt > /mnt/saved.txt &&
		cat /mnt/saved.txt`})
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
			files := (Files{Store: store, Account: "one", Cwd: "local:///mnt/project"}).Tools()
			path := map[string]any{"path": "notes/message.txt"}
			write := map[string]any{"path": "notes/message.txt", "content": "original\n"}
			if withRules {
				if err := store.Write(ctx, "one", "/project/AGENTS.md", []byte("Root rules"), 0600, true, false); err != nil {
					t.Fatal(err)
				}
				if err := store.Write(ctx, "one", "/project/notes/AGENTS.override.md", []byte("Project rules"), 0600, true, false); err != nil {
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
			write["content"] = "overwritten\n"
			if result := invoke(t, files.Write(), write); result.IsError {
				t.Fatal(result.Content)
			}
			read := invoke(t, files.Read(), path)
			if read.IsError || read.ScriptValue != "overwritten\n" {
				t.Fatalf("overwrite not visible: %+v", read)
			}
			edit := invoke(t, files.Edit(), map[string]any{"path": "notes/message.txt", "edits": []map[string]string{{"oldText": "overwritten", "newText": "edited"}}})
			if edit.IsError {
				t.Fatal(edit.Content)
			}
			read = invoke(t, files.Read(), path)
			if read.IsError || !strings.HasPrefix(read.Content, "edited") {
				t.Fatalf("edited read: %+v", read)
			}
			if withRules {
				digest, err := store.Revision(ctx, "one", "/project/AGENTS.md")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(root, "blobs", digest[:2], digest[2:])); err != nil {
					t.Fatal(err)
				}
				_, err = files.Read().Run(ctx, model.ToolCall{Input: `{"path":"notes/message.txt"}`})
				if err == nil || !strings.Contains(err.Error(), "stored content missing") {
					t.Fatalf("lost rule content was treated as an absent rule: %v", err)
				}
			}
		})
	}
}

func TestProtectedMountsAndAccountIsolation(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	space := Namespace{Store: store, Account: "one"}
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "writing", "root"); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		InstructionsPath:                        "global rules",
		MountRoot + "/writing/example/SKILL.md": "skill",
		MountRoot + "/skills/example/SKILL.md":  "ordinary skill-shaped file",
		MountRoot + "/kept.txt":                 "keep me",
	} {
		if err := space.Write(ctx, name, []byte(body), 0600, true, true); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	fileSystem := Files{Store: store, Account: "one", RemoteAllowed: true, Cwd: "sftp://box/device"}
	for _, name := range []string{"/", MountRoot, InstructionsPath, "local:///AGENTS.md"} {
		if name == "/" {
			name = "local:///"
		}
		if err := fileSystem.Remove(ctx, corefs.Path(name), corefs.RemoveOptions{Recursive: true}); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("remove %s: %v", name, err)
		}
		if err := fileSystem.Rename(ctx, corefs.Path(name), corefs.Path(MountRoot+"/moved")); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("rename %s: %v", name, err)
		}
	}
	if err := fileSystem.Rename(ctx, corefs.Path(MountRoot+"/kept.txt"), corefs.Path(InstructionsPath)); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("rename over instructions: %v", err)
	}
	items := fileSystem.Tools()
	read := invoke(t, items.Read(), map[string]any{"path": InstructionsPath})
	if read.IsError || read.ScriptValue != "global rules" {
		t.Fatalf("read instructions for edit: %+v", read)
	}
	if moved := invoke(t, items.Move(), map[string]string{"from": InstructionsPath, "to": "/mnt/copied.md"}); !moved.IsError || !strings.Contains(moved.Content, "permission denied") {
		t.Fatalf("protected move: %+v", moved)
	}
	if _, err := space.Stat(ctx, MountRoot+"/copied.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("protected move wrote a copy: %v", err)
	}
	if edit := invoke(t, items.Edit(), map[string]any{"path": InstructionsPath, "edits": []map[string]string{{"oldText": "global rules", "newText": "edited by file tool"}}}); edit.IsError {
		t.Fatalf("normal instructions edit: %+v", edit)
	}
	if body, err := fileSystem.ReadFile(ctx, corefs.Path(MountRoot+"/writing/example/SKILL.md"), 32); err != nil || string(body) != "skill" {
		t.Fatalf("local mount with remote cwd: %q, %v", body, err)
	}
	if err := fileSystem.Remove(ctx, corefs.Path(MountRoot+"/writing/example"), corefs.RemoveOptions{Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if body, err := space.Read(ctx, MountRoot+"/skills/example/SKILL.md"); err != nil || string(body) != "ordinary skill-shaped file" {
		t.Fatalf("special delete changed ordinary file: %q, %v", body, err)
	}
	if body, err := (Namespace{Store: store, Account: "two"}).Read(ctx, InstructionsPath); err != nil || len(body) != 0 {
		t.Fatalf("cross-account instructions: %q, %v", body, err)
	}
	isolated := Namespace{Store: store, Account: "one", Root: "/private-project"}
	for _, name := range []string{InstructionsPath, MountRoot + "/kept.txt"} {
		if _, err := isolated.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("private project saw %s: %v", name, err)
		}
	}
	if err := isolated.Write(ctx, "/mnt/AGENTS.md", []byte("private"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if body, err := isolated.Read(ctx, MountRoot+"/AGENTS.md"); err != nil || string(body) != "private" {
		t.Fatalf("private rules path: %q, %v", body, err)
	}

	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `
		rm -rf /mnt /AGENTS.md 2>/dev/null && exit 10
		mv -f /AGENTS.md /mnt/kept.txt 2>/dev/null && exit 11
		mv -f /AGENTS.md /tmp/renamed 2>/dev/null && exit 12
		test ! -e /tmp/renamed || exit 13
		echo runtime > /tmp/source
		mv -f /tmp/source /AGENTS.md 2>/dev/null && exit 14
		ln -f /tmp/source /AGENTS.md 2>/dev/null && exit 15
		ln -f /AGENTS.md kept.txt 2>/dev/null && exit 18
		test "$(cat /AGENTS.md)" = 'edited by file tool' || exit 16
		test "$(cat kept.txt)" = 'keep me' || exit 17
		echo edited > /AGENTS.md && cat /AGENTS.md
	`})
	if result.IsError || result.Content != "Exit 0\nedited\n" {
		t.Fatalf("protected Bash mounts: %+v", result)
	}
	if body, err := space.Read(ctx, InstructionsPath); err != nil || string(body) != "edited\n" {
		t.Fatalf("instructions edit did not persist: %q, %v", body, err)
	}
}

func TestBashMoveOverwritePreservesReplacedFile(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "writing", "root"); err != nil {
		t.Fatal(err)
	}
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{FFmpegEnabled: true})
	result := invoke(t, shell, map[string]string{"command": `
		echo source > source.txt && echo original > target.txt &&
		mv -n source.txt target.txt &&
		test "$(cat source.txt)" = source && test "$(cat target.txt)" = original || exit 10
		mv -f missing.txt target.txt 2>/dev/null && exit 11
		test "$(cat target.txt)" = original || exit 12
		mv -f source.txt target.txt &&
		test ! -e source.txt && test "$(cat target.txt)" = source
	`})
	if result.IsError || result.Content != "Exit 0\n" {
		t.Fatalf("Bash overwrite: %+v", result)
	}
	items, err := store.ListTrash(ctx, "one", "", 10)
	if err != nil || len(items) != 1 || items[0].Path != "/target.txt" || items[0].Size != int64(len("original\n")) {
		t.Fatalf("replaced target in trash: %+v, %v", items, err)
	}
	if err := store.Rename(ctx, "one", "/target.txt", "/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreTrash(ctx, "one", items[0].ID); err != nil {
		t.Fatal(err)
	}
	if body, err := store.Read(ctx, "one", "/target.txt"); err != nil || string(body) != "original\n" {
		t.Fatalf("restored original: %q, %v", body, err)
	}
}

func TestAccountInstructionMountUsesAgentScope(t *testing.T) {
	store, _ := workspaceStore(t)
	ctx := t.Context()
	const conversationRules = "conversationmarker"
	const claraRules = "claramarker"
	conversation := Namespace{Store: store, Account: "one"}
	options := WorkspaceOptions{ResidentInstructions: true}
	clara := Namespace{Store: store, Account: "one", WorkspaceOptions: options}
	if err := conversation.Write(ctx, InstructionsPath, []byte(conversationRules), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if body, err := clara.Read(ctx, InstructionsPath); err != nil || len(body) != 0 {
		t.Fatalf("Clara started with another Agent's instructions: %q, %v", body, err)
	}
	shell := BashTool(clara, nil, func() string { return DefaultCwd }, CommandOptions{})
	write := invoke(t, shell, map[string]string{"command": "printf %s " + claraRules + " > " + InstructionsPath})
	if write.IsError || write.Content != "Exit 0\n" {
		t.Fatalf("shell could not save Clara's rules: %+v", write)
	}
	for _, tc := range []struct {
		workspace  Namespace
		own, other string
	}{
		{conversation, conversationRules, claraRules},
		{clara, claraRules, conversationRules},
	} {
		files := (Files{Store: store, Account: "one", WorkspaceOptions: tc.workspace.WorkspaceOptions}).Tools()
		read := invoke(t, files.Read(), map[string]any{"path": InstructionsPath})
		if read.IsError || read.Content != tc.own {
			t.Fatalf("file tool read the wrong instructions: %+v", read)
		}
		hits, err := tc.workspace.search(ctx, "/", "AGENTS", "", "", 12)
		if err != nil || len(hits.Hits) != 1 || hits.Hits[0].Path != InstructionsPath {
			t.Fatalf("search for own rules returned %+v: %v", hits, err)
		}
		for _, body := range []string{tc.own, tc.other} {
			hits, err = tc.workspace.search(ctx, "/", body, "", "", 12)
			if err != nil || len(hits.Hits) != 0 {
				t.Fatalf("search for instruction body returned %+v: %v", hits, err)
			}
		}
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

func TestMountedWorkspacePaths(t *testing.T) {
	for _, test := range []struct{ raw, cwd, root, want string }{
		{"note.md", "", "", "local:///mnt/note.md"},
		{"note.md", "local:///mnt/old", "", "local:///mnt/old/note.md"},
		{"../mnt/writing/demo/SKILL.md", DefaultCwd, "", "local:///mnt/writing/demo/SKILL.md"},
		{"/mnt/writing/demo/SKILL.md", "sftp://box/", "", "local:///mnt/writing/demo/SKILL.md"},
		{"sftp://box/mnt/writing/demo/SKILL.md", DefaultCwd, "", "sftp://box/mnt/writing/demo/SKILL.md"},
		{"local:///AGENTS.md", DefaultCwd, "/private-project", "local:///AGENTS.md"},
		{"/mnt/.agents/skills/demo/SKILL.md", DefaultCwd, "", "local:///mnt/.agents/skills/demo/SKILL.md"},
		{"/", DefaultCwd, "", "local:///"},
	} {
		value, err := ResolveWorkspace(test.raw, test.cwd, test.root)
		if err != nil || value.String() != test.want {
			t.Errorf("resolve %s with cwd %s: %s, %v; want %s", test.raw, test.cwd, value.String(), err, test.want)
		}
	}
	project := "/private-project"
	for _, root := range []string{"", project} {
		physical := root + "/input.txt"
		virtual, ok := SpacePath(root, physical)
		if !ok || virtual != MountRoot+"/input.txt" {
			t.Fatalf("virtual attachment path: %q, %t", virtual, ok)
		}
		if restored, ok := StoragePath(root, virtual); !ok || restored != physical {
			t.Fatalf("physical attachment path: %q, %t", restored, ok)
		}
	}
	if _, ok := SpacePath(project, "/outside.txt"); ok {
		t.Error("ordinary attachment escaped project scope")
	}
	if _, ok := StoragePath("", MountRoot+"/cats/cat.png"); !ok {
		t.Error("sticker not mapped to ordinary storage")
	}
	if kind, physical, ok := (Namespace{}).AccountPath(MountRoot + "/cats/cat.png"); !ok || kind != blob.Space || physical != "/cats/cat.png" {
		t.Errorf("account sticker path: %q, %q, %t", kind, physical, ok)
	}
	if _, _, ok := (Namespace{}).AccountPath("/"); ok {
		t.Error("synthetic mount root mapped to storage")
	}
}

func TestBashWorkspaceOneShot(t *testing.T) {
	store, _ := workspaceStore(t)
	shell := BashTool(Namespace{Store: store, Account: "one"}, nil, func() string { return DefaultCwd }, CommandOptions{})
	result := invoke(t, shell, map[string]any{"command": "cat; printf out; printf err >&2; exit 12", "timeout": 2})
	value, ok := result.ScriptValue.(tool.BashOutput)
	if !ok || !result.IsError || value.ExitCode != 12 || value.Output != "outerr" {
		t.Fatalf("go-bash: %+v", result)
	}
	timed := invoke(t, shell, map[string]any{"command": "printf partial; sleep 5", "timeout": 0.5})
	if !timed.IsError || timed.ScriptValue != nil || !strings.Contains(timed.Content, "Command timed out after 0.5 seconds.") || !strings.Contains(timed.Content, "partial") {
		t.Fatalf("go-bash timeout: %+v", timed)
	}
}

func TestWorkspaceMutationKeyAliases(t *testing.T) {
	f := Files{Account: "one", Cwd: DefaultCwd, RemoteAllowed: true}
	key, err := f.MutationKey("example.txt")
	if err != nil {
		t.Fatal(err)
	}
	absolute, err := f.MutationKey(corefs.Path(DefaultCwd + "/example.txt"))
	if err != nil || key != absolute {
		t.Fatalf("alias mismatch %q and %q, %v", key, absolute, err)
	}
	f.Account = "two"
	other, err := f.MutationKey("example.txt")
	if err != nil || other == key {
		t.Fatalf("account separation: %q and %q, %v", key, other, err)
	}
}
