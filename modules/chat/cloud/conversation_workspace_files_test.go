package conversation_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil"
	"clara/pkg/model"
	"clara/pkg/util/id"
)

func TestConversationWorkspaceListsAndReadsAuthorizedAttachments(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, other := agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s)
	foreign, err := s.Conversations.Create(ctx, "two", "Foreign chat", false)
	if err != nil {
		t.Fatal(err)
	}
	root := blob.LibraryFileRoot
	upload := func(name string) string {
		t.Helper()
		f, _, err := s.Blobs.CreateChatUpload(ctx, "one", name, name, strings.NewReader("attachment fixture"))
		if err != nil {
			t.Fatal(err)
		}
		return f.Path
	}
	good, staged, queued, removed := upload("图片.txt"), upload("stage.txt"), upload("queue.txt"), upload("removed.txt")
	group := path.Dir(good)
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{good}, Mode: "steer", RequestID: "visible"}); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	namespace := s.Workspace.WorkspaceNamespace(j)

	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	nodeID, err := blob.ResolveFileID(ctx, s.DB.Client, blob.ChatFileID(good))
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := fmt.Sprintf("%s/%d/%s", root, nodeID, path.Base(good))
	if _, err := namespace.Read(ctx, legacyPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read through a numeric attachment path: %v", err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{queued}, Mode: "queue", RequestID: "queued"}); err != nil {
		t.Fatal(err)
	}
	removedInput, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Paths: []string{removed}, Mode: "queue", RequestID: "removed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return chats.RemoveSubmissions(ctx, tx, chat.ID, removedInput.MessageID)
	}); err != nil {
		t.Fatal(err)
	}
	otherFile, err := s.Blobs.CreateChatOutput(ctx, "one", other.ID, "other.txt", []byte("private"), nil)
	if err != nil {
		t.Fatal(err)
	}
	foreignFile, err := s.Blobs.CreateChatOutput(ctx, "two", foreign.ID, "foreign.txt", []byte("private"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{staged, foreignFile.Path, path.Dir(foreignFile.Path), root + "/9999999"} {
		if _, err := namespace.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat %s = %v", name, err)
		}
	}
	refs, err := s.Blobs.ChatFileConversations(ctx, "one", blob.ChatFileID(removed))
	if err != nil || len(refs) != 0 {
		t.Fatalf("withdrawn reference: %+v, %v", refs, err)
	}
	for _, item := range []struct {
		directory string
		children  []string
	}{{group, []string{good}}, {path.Dir(otherFile.Path), []string{otherFile.Path}}} {
		entries, err := namespace.List(ctx, item.directory)
		if err != nil || !slices.EqualFunc(entries, item.children, func(entry blob.Entry, name string) bool { return entry.Path == name }) {
			t.Fatalf("list %s = %+v, %v", item.directory, entries, err)
		}
	}
	mounts, err := namespace.List(ctx, "/")
	if err != nil || !slices.ContainsFunc(mounts, func(entry blob.Entry) bool { return entry.Path == root && entry.Mode.IsDir() }) {
		t.Fatalf("mounts = %+v, %v", mounts, err)
	}
	for _, name := range []string{root, group, good} {
		if _, _, ok := namespace.AccountPath(name); ok {
			t.Errorf("attachment mount exposed an account path: %s", name)
		}
		if err := namespace.Remove(ctx, name, true); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("remove %s = %v", name, err)
		}
		if err := namespace.Write(ctx, name, []byte("overwrite"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("write %s = %v", name, err)
		}
	}
	if err := namespace.Mkdir(ctx, root+"/"+id.New("libfile"), 0755, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("mkdir -p in the attachment mount = %v", err)
	}
	if err := namespace.Mkdir(ctx, group, 0755, true); err != nil {
		t.Fatalf("mkdir -p on an existing attachment group = %v", err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", WorkspaceOptions: s.Workspace.WorkspaceOptions(j), Cwd: "local://" + group}
	tools := files.Tools()
	result, err := tools.List().Run(ctx, model.ToolCall{Input: `{"path":"."}`})
	if err != nil || result.IsError || !strings.Contains(result.Content, "图片.txt") {
		t.Fatalf("attachment listing: %q, %v", result.Content, err)
	}
	result, err = tools.Read().Run(ctx, model.ToolCall{Input: `{"path":"图片.txt"}`})
	if err != nil || result.IsError || !strings.Contains(result.Content, "attachment fixture") {
		t.Fatalf("attachment read: %q, %v", result.Content, err)
	}
	if err := s.Blobs.Write(ctx, "one", "/unrelated.txt", []byte("conversation-search-fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	result, err = tools.Search().Run(ctx, model.ToolCall{Input: `{"path":"` + group + `","query":"conversation-search-fixture"}`})
	if err != nil || result.IsError || result.Content != `{"hits":[]}` {
		t.Fatalf("attachment search scope = %q, %v", result.Content, err)
	}
	if err := s.Blobs.Remove(ctx, "one", blob.DefaultChatFolder+"/图片.txt", false); err != nil {
		t.Fatal(err)
	}
	if rest, err := namespace.List(ctx, group); !errors.Is(err, fs.ErrNotExist) || len(rest) != 0 {
		t.Fatalf("workspace attachments after deletion: %+v, %v", rest, err)
	}
	if _, err := namespace.ConversationFile(ctx, good); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted attachment remains readable: %v", err)
	}
}

func TestConversationWorkspaceReferencesLiveLibraryFolders(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	chat, unrelated := agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s)
	folder, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "notes", "root")
	check(err)
	alias := blob.LibraryFileRoot + "/" + folder.ID + "/" + folder.Name
	input := chats.SubmitInput{Paths: []string{alias}, Mode: "steer", RequestID: "folder-only"}
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, input)
	check(err)
	retried, err := s.Conversations.Submit(ctx, "one", chat.ID, input)
	check(err)
	if sent.MessageID != retried.MessageID {
		t.Fatalf("message id changed on retry: %q and %q", sent.MessageID, retried.MessageID)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	check(err)
	_, err = s.Execution.Receive(ctx, j, state)
	check(err)
	row, err := s.DB.Message.Query().Where(message.KeyEQ(sent.MessageID)).Only(ctx)
	check(err)
	attachment, err := chatlog.MessageFile(row)
	check(err)
	if attachment == nil || !attachment.Directory || attachment.Path != alias || !strings.Contains(chatlog.WithAttachments("", []chatlog.MessageAttachment{*attachment}, ""), "Folder attachment: ") {
		t.Fatalf("folder attachment = %+v", attachment)
	}
	workspace := s.Workspace.WorkspaceNamespace(j)
	assertRead := func(namespace agentfs.Namespace, name, want string) {
		t.Helper()
		body, err := namespace.Read(ctx, name)
		if err != nil || string(body) != want {
			t.Fatalf("read %q = %q, %v", name, body, err)
		}
	}
	entry, err := workspace.Stat(ctx, alias)
	if err != nil || !entry.Mode.IsDir() || entry.Mode.Perm()&0222 != 0 {
		t.Fatalf("folder stat = %+v, %v", entry, err)
	}
	group, err := workspace.List(ctx, path.Dir(alias))
	if err != nil || len(group) != 1 || group[0].Path != alias || group[0].Mode != entry.Mode {
		t.Fatalf("folder attachment group = %+v, %v", group, err)
	}
	entries, err := workspace.List(ctx, alias)
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty folder = %+v, %v", entries, err)
	}
	for _, access := range []func() error{
		func() error { _, err := s.Blobs.ChatFileContent(ctx, "one", alias); return err },
		func() error {
			_, err := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: unrelated.ID}}).Stat(ctx, alias)
			return err
		},
	} {
		if err := access(); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("folder accessible as a file or from an unrelated chat: %v", err)
		}
	}
	check(s.Blobs.Write(ctx, "one", "/notes/sub/report.txt", []byte("live content"), 0600, true, false))
	check(s.Blobs.Write(ctx, "one", "/notes/sub/report-summary.txt", []byte("summary"), 0600, false, false))
	check(s.Blobs.Rename(ctx, "one", "/notes", "/renamed"))
	assertRead(workspace, alias+"/sub/report.txt", "live content")
	entries, err = workspace.List(ctx, alias)
	if err != nil || len(entries) != 1 || entries[0].Path != alias+"/sub" || !entries[0].Mode.IsDir() {
		t.Fatalf("folder entries = %+v, %v", entries, err)
	}
	page, err := s.Blobs.SearchConversationWorkspaceFiles(ctx, "one", chat.ID, alias, "report", "", 1)
	if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != alias+"/sub/report.txt" || page.NextCursor == "" {
		t.Fatalf("folder search = %+v, %v", page, err)
	}
	page, err = s.Blobs.SearchConversationWorkspaceFiles(ctx, "one", chat.ID, alias, "report", page.NextCursor, 1)
	if err != nil || len(page.Hits) != 1 || page.Hits[0].Path != alias+"/sub/report-summary.txt" || page.NextCursor != "" {
		t.Fatalf("continued folder search = %+v, %v", page, err)
	}
	if err := workspace.Write(ctx, alias+"/sub/report.txt", []byte("overwrite"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("write via attachment folder = %v", err)
	}
	check(s.Execution.Finish(ctx, j, state, "completed", ""))
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "Branch", "")
	check(err)
	assertRead(s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: branch.ID}}), alias+"/sub/report.txt", "live content")
	check(s.Blobs.RemoveLibraryNode(ctx, "one", folder.ID))
	if _, err := workspace.Read(ctx, alias+"/sub/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read from trashed folder = %v", err)
	}
	trash, err := s.Blobs.ListTrash(ctx, "one", "", 10)
	check(err)
	if len(trash) != 1 {
		t.Fatalf("trash = %+v", trash)
	}
	check(s.Blobs.RestoreTrash(ctx, "one", trash[0].ID))
	assertRead(workspace, alias+"/sub/report.txt", "live content")
}

func TestConversationWorkspaceRechecksSharedLibraryFolderAccess(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	chat := agenttest.OrdinaryTest(t, s)
	folder, err := s.Blobs.CreateLibraryNode(ctx, "two", "folder", "shared", "root")
	check(err)
	check(s.Blobs.Write(ctx, "two", "/shared/report.txt", []byte("shared content"), 0600, false, false))
	alias := blob.LibraryFileRoot + "/" + folder.ID + "/" + folder.Name
	input := chats.SubmitInput{Paths: []string{alias}, Mode: "steer", RequestID: "shared-folder"}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, input); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("attached an unshared folder: %v", err)
	}
	link, err := s.Blobs.CreateShareLink(ctx, "two", sharing.ShareTarget{EntryID: folder.ID}, sharing.ShareLinkOptions{Role: blob.ShareViewer}, testutil.ShareLinkBox(t))
	check(err)
	_, err = s.Blobs.AcceptShareLink(ctx, "one", link.Token, link.Role)
	check(err)
	_, err = s.Conversations.Submit(ctx, "one", chat.ID, input)
	check(err)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: chat.ID}}
	workspace := s.Workspace.WorkspaceNamespace(j)
	if body, err := workspace.Read(ctx, alias+"/report.txt"); err != nil || string(body) != "shared content" {
		t.Fatalf("read shared folder = %q, %v", body, err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", WorkspaceOptions: s.Workspace.WorkspaceOptions(j)}
	source, err := files.ReadFileSource(ctx, alias+"/report.txt", 1024)
	check(err)
	if !source.Sensitive {
		t.Fatal("shared folder content lost its sensitivity")
	}
	check(s.Blobs.RemoveMember(ctx, "two", folder.ID, "one"))
	if _, err := workspace.List(ctx, alias); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("list revoked shared folder = %v", err)
	}
	if _, err := workspace.Read(ctx, alias+"/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read revoked shared folder = %v", err)
	}
	if err := files.ValidateFileSource(ctx, source, 1024); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("validate revoked shared file source = %v", err)
	}
}

func TestConversationWorkspaceTemporaryAndRetainedAttachments(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	current, retained, deleted := agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s)
	clara, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u9644\u4ef6\u4e00", "temporary-files-first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u9644\u4ef6\u4e8c", "temporary-files-second")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Conversations.Create(ctx, "two", "\u5176\u4ed6\u8d26\u53f7", false)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, fixture := range []struct{ name, account, source string }{
		{"current", "one", current.ID}, {"retained", "one", retained.ID}, {"trashed", "one", deleted.ID},
		{"first", "one", first.ID}, {"second", "one", second.ID}, {"foreign", "two", other.ID},
	} {
		f, err := s.Blobs.CreateChatOutput(ctx, fixture.account, fixture.source, fixture.name+".txt", []byte(fixture.name), nil)
		if err != nil {
			t.Fatal(err)
		}
		paths[fixture.name] = f.Path
	}
	if err := s.Conversations.DeleteConversation(ctx, "one", retained.ID, nil); err != nil {
		t.Fatal(err)
	}
	remove := true
	if err := s.Conversations.DeleteConversation(ctx, "one", deleted.ID, &remove); err != nil {
		t.Fatal(err)
	}
	for _, watched := range []struct{ owner, kind, temporaryFile string }{
		{current.ID, "ordinary", ""}, {clara.ID, "clara", ""}, {first.ID, "ordinary", "first"}, {second.ID, "ordinary", "second"},
	} {
		workspace := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: watched.owner, Kind: watched.kind}})
		entries, err := workspace.List(ctx, blob.LibraryFileRoot)
		want := []string{path.Dir(paths["current"]), path.Dir(paths["retained"])}
		if watched.temporaryFile != "" {
			want = append(want, path.Dir(paths[watched.temporaryFile]))
		}
		slices.Sort(want)
		if err != nil || !slices.EqualFunc(entries, want, func(a blob.Entry, b string) bool { return a.Path == b }) {
			t.Fatalf("entries = %+v, want %v, %v", entries, want, err)
		}
		for _, excluded := range []string{"first", "second", "foreign", "trashed"} {
			if excluded == watched.temporaryFile {
				continue
			}
			if _, err := workspace.Read(ctx, paths[excluded]); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("read %q from %+v = %v", excluded, watched, err)
			}
		}
	}
	if err := s.Conversations.DiscardTemporaryConversation(ctx, "one", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: current.ID}}).Read(ctx, paths["first"]); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("discarded temporary file = %v", err)
	}
}

func TestConversationWorkspaceSearchPaginatesAcrossConversations(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	first, second := agenttest.OrdinaryTest(t, s), agenttest.OrdinaryTest(t, s)
	const term = "archivehint"
	const root = blob.LibraryFileRoot
	var group string
	for index := range 14 {
		origin := first.ID
		if index%2 == 0 {
			origin = second.ID
		}
		ref, err := s.Blobs.CreateChatOutput(ctx, "one", origin, fmt.Sprintf("%s-%02d.txt", term, index), []byte("content"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			group = path.Dir(ref.Path)
		}
	}
	if err := s.Blobs.Write(ctx, "one", "/"+term+".txt", []byte(term), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	workspace := func(id string) agentfs.Files {
		return agentfs.Files{Store: s.Blobs, Account: "one", WorkspaceOptions: s.Workspace.WorkspaceOptions(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: id, Kind: "ordinary"}})}
	}
	type searchResult struct {
		Hits []struct{ Path, Title string } `json:"hits"`
		Next string                         `json:"next_cursor"`
	}
	search := func(id, name, cursor string, wantError bool) searchResult {
		t.Helper()
		input := fmt.Sprintf(`{"path":%q,"query":%q,"cursor":%q}`, name, term, cursor)
		result, err := workspace(id).Tools().Search().Run(ctx, model.ToolCall{Input: input})
		if err != nil || result.IsError != wantError {
			t.Fatalf("search %q: %+v, %v", name, result, err)
		}
		var response searchResult
		if !wantError {
			if err := json.Unmarshal([]byte(result.Content), &response); err != nil {
				t.Fatal(err)
			}
		}
		return response
	}
	start := search(first.ID, root, "", false)
	if len(start.Hits) != 12 || start.Next == "" {
		t.Fatalf("first search page = %+v", start)
	}
	end := search(first.ID, root, start.Next, false)
	if len(end.Hits) != 2 || end.Next != "" {
		t.Fatalf("second search page = %+v", end)
	}
	seen := map[string]bool{}
	for _, hit := range append(start.Hits, end.Hits...) {
		if !strings.HasPrefix(hit.Path, "local://"+root+"/") || seen[hit.Path] {
			t.Fatalf("unexpected or repeated result %+v", hit)
		}
		seen[hit.Path] = true
	}
	search(second.ID, root, start.Next, true)
	search(first.ID, group, start.Next, true)
	if scoped := search(first.ID, group, "", false); len(scoped.Hits) != 1 || scoped.Next != "" {
		t.Fatalf("scoped search = %+v", scoped)
	}
	all := search(first.ID, agentfs.MountRoot, "", false)
	if len(all.Hits) != 12 || all.Next == "" {
		t.Fatalf("whole workspace search = %+v", all)
	}
	found := map[string]bool{}
	for {
		for _, hit := range all.Hits {
			found[hit.Path] = true
		}
		if all.Next == "" {
			break
		}
		all = search(first.ID, agentfs.MountRoot, all.Next, false)
	}
	if !found["local://"+agentfs.MountRoot+"/"+term+".txt"] {
		t.Fatal("physical workspace search missed the unrelated file")
	}
}
