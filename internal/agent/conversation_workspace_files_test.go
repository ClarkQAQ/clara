package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
)

func TestConversationWorkspaceListsAndReadsAuthorizedAttachments(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, other := ordinaryTest(t, s), ordinaryTest(t, s)
	foreign, err := s.Create(ctx, "two", "Foreign chat", false)
	if err != nil {
		t.Fatal(err)
	}
	root := blob.ConversationFileRoot
	group := root + "/8961a817-0caa-4aa0-8cac-74f5dff02c22"
	good := group + "/\u56fe\u7247.txt"
	staged := group + "/stage.txt"
	queued := group + "/queue.txt"
	removed := group + "/removed.txt"
	for _, name := range []string{good, staged, queued, removed} {
		if err := s.Blobs.Scope(blob.ConversationFiles).Write(ctx, "one", name, []byte("attachment fixture"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{good}, Mode: "steer", RequestID: "visible"}); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, chat.ID)
	namespace := s.workspaceNamespace(j)
	if _, err := namespace.Stat(ctx, group); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("attachment group before delivery = %v", err)
	}
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{queued}, Mode: "queue", RequestID: "queued"}); err != nil {
		t.Fatal(err)
	}
	removedInput, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{removed}, Mode: "queue", RequestID: "removed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return removeSubmissions(ctx, tx, chat.ID, removedInput.MessageID)
	}); err != nil {
		t.Fatal(err)
	}
	otherFile, foreignFile := group+"/other.txt", root+"/foreign/foreign.txt"
	for _, item := range []struct{ account, conversation, name string }{
		{"one", other.ID, otherFile},
		{"two", foreign.ID, foreignFile},
	} {
		if err := s.Blobs.WriteConversationFile(ctx, item.account, item.conversation, "Other conversation", item.name, []byte("private"), nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{staged, queued, removed, foreignFile, path.Dir(foreignFile), root + "/missing"} {
		if _, err := namespace.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stat %s = %v", name, err)
		}
	}
	for _, item := range []struct {
		directory string
		children  []string
	}{{root, []string{group}}, {group, []string{otherFile, good}}} {
		entries, err := namespace.List(ctx, item.directory)
		if err != nil || !slices.EqualFunc(entries, item.children, func(entry blob.Entry, name string) bool { return entry.Path == name }) {
			t.Fatalf("list %s = %+v, %v", item.directory, entries, err)
		}
	}
	mounts, err := namespace.List(ctx, agentfs.MountRoot)
	if err != nil || !slices.ContainsFunc(mounts, func(entry blob.Entry) bool { return entry.Path == root && entry.Mode.IsDir() }) {
		t.Fatalf("mounts = %+v, %v", mounts, err)
	}
	for _, name := range []string{root, group, good} {
		if err := namespace.Remove(ctx, name, true); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("remove %s = %v", name, err)
		}
		if err := namespace.Write(ctx, name, []byte("overwrite"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("write %s = %v", name, err)
		}
	}
	if err := namespace.Mkdir(ctx, root+"/new", 0755, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("mkdir -p in the attachment mount = %v", err)
	}
	if err := namespace.Mkdir(ctx, group, 0755, true); err != nil {
		t.Fatalf("mkdir -p on an existing attachment group = %v", err)
	}
	shell := agentfs.CommandToolWithNamespace(namespace, nil, func() string { return agentfs.DefaultCwd }, false)
	input, err := json.Marshal(agentfs.Command{Script: "cd " + group + " && ls -la && cat '\u56fe\u7247.txt'"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := shell.Run(ctx, model.ToolCall{Input: string(input)})
	if err != nil || !strings.HasPrefix(result.Content, "Exit 0\n") || !strings.Contains(result.Content, "\u56fe\u7247.txt") ||
		!strings.Contains(result.Content, "attachment fixture") || !strings.Contains(result.Content, "other.txt") {
		t.Fatalf("shell output = %q, %v", result.Content, err)
	}
	if err := s.Blobs.Write(ctx, "one", "/unrelated.txt", []byte("conversation-search-fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", WorkspaceOptions: s.workspaceOptions(j)}
	result, err = files.Tools().Search().Run(ctx, model.ToolCall{Input: `{"path":"` + group + `","query":"conversation-search-fixture"}`})
	if err != nil || result.IsError || result.Content != `{"hits":[]}` {
		t.Fatalf("attachment search scope = %q, %v", result.Content, err)
	}
	if err := s.Blobs.Scope(blob.ConversationFiles).Remove(ctx, "one", good, false); err != nil {
		t.Fatal(err)
	}
	if rest, err := namespace.List(ctx, group); err != nil || len(rest) != 1 || rest[0].Path != otherFile {
		t.Fatalf("workspace attachments after deletion: %+v, %v", rest, err)
	}
	if _, err := namespace.ConversationFile(ctx, good); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted attachment remains readable: %v", err)
	}
}

func TestConversationWorkspaceListsPublishedLegacyBranchAttachments(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, branch := ordinaryTest(t, s), ordinaryTest(t, s)
	group := blob.ConversationFileRoot + "/legacy"
	inherited, sibling := group+"/inherited.txt", group+"/sibling.txt"
	for _, name := range []string{inherited, sibling} {
		if err := s.Blobs.WriteConversationFile(ctx, "one", chat.ID, chat.Title, name, []byte(name), nil); err != nil {
			t.Fatal(err)
		}
	}
	attachment, err := json.Marshal(MessageAttachment{Path: inherited, Name: "inherited.txt"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.Message.Create().SetKey("old-branch-attachment").SetConversationID(branch.ID).SetTurnID("").
		SetRole("user").SetBody("").SetCreatedAt(now()).SetAttachment(attachment).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Conversation.UpdateOneID(branch.ID).SetBranchAfterMessageSequence(row.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	namespace := s.workspaceNamespace(job{account: "one", conversation: branch.ID})
	entries, err := namespace.List(ctx, group)
	if err != nil || len(entries) != 2 || entries[0].Path != inherited || entries[1].Path != sibling {
		t.Fatalf("legacy branch entries = %+v, %v", entries, err)
	}
	if body, err := namespace.Read(ctx, inherited); err != nil || string(body) != inherited {
		t.Fatalf("legacy branch attachment = %q, %v", body, err)
	}
	if body, err := namespace.Read(ctx, sibling); err != nil || string(body) != sibling {
		t.Fatalf("same-account sibling = %q, %v", body, err)
	}
}

func TestConversationWorkspaceTemporaryAndRetainedAttachments(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	current, retained, deleted := ordinaryTest(t, s), ordinaryTest(t, s), ordinaryTest(t, s)
	clara, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u9644\u4ef6\u4e00", "temporary-files-first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u9644\u4ef6\u4e8c", "temporary-files-second")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Create(ctx, "two", "\u5176\u4ed6\u8d26\u53f7", false)
	if err != nil {
		t.Fatal(err)
	}
	const group = blob.ConversationFileRoot + "/attachment-boundaries"
	for _, fixture := range []struct{ name, source string }{
		{"current", current.ID}, {"retained", retained.ID}, {"trashed", deleted.ID}, {"first", first.ID},
		{"second", second.ID}, {"legacy", blob.LegacyConversationFileSource}, {"mismatched-origin", other.ID},
	} {
		name := group + "/" + fixture.name + ".txt"
		if err := s.Blobs.WriteConversationFile(ctx, "one", fixture.source, fixture.name, name, []byte(fixture.name), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteConversation(ctx, "one", retained.ID, nil); err != nil {
		t.Fatal(err)
	}
	remove := true
	if err := s.DeleteConversation(ctx, "one", deleted.ID, &remove); err != nil {
		t.Fatal(err)
	}
	for _, watched := range []struct{ owner, kind, temporaryFile string }{
		{current.ID, "ordinary", ""}, {clara.ID, "clara", ""}, {first.ID, "ordinary", "first"}, {second.ID, "ordinary", "second"},
	} {
		workspace := s.workspaceNamespace(job{account: "one", conversation: watched.owner, kind: watched.kind})
		entries, err := workspace.List(ctx, group)
		wanted := []string{"current.txt", "legacy.txt", "retained.txt"}
		if watched.temporaryFile != "" {
			wanted = append(wanted, watched.temporaryFile+".txt")
			slices.Sort(wanted)
		}
		if err != nil || !slices.EqualFunc(entries, wanted, func(entry blob.Entry, name string) bool { return path.Base(entry.Path) == name }) {
			t.Fatalf("visible files for %+v = %+v, %v", watched, entries, err)
		}
		for _, excluded := range []string{"first", "second", "mismatched-origin", "trashed"} {
			if excluded == watched.temporaryFile {
				continue
			}
			if _, err := workspace.Read(ctx, group+"/"+excluded+".txt"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("read %q from %+v = %v", excluded, watched, err)
			}
		}
	}
	if err := s.DiscardTemporaryConversation(ctx, "one", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspaceNamespace(job{account: "one", conversation: current.ID}).Read(ctx, group+"/first.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("discarded temporary file = %v", err)
	}
}

func TestConversationWorkspaceSearchPaginatesAcrossConversations(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	first, second := ordinaryTest(t, s), ordinaryTest(t, s)
	const term = "archivehint"
	const root = blob.ConversationFileRoot
	for index := range 14 {
		origin := first.ID
		if index%2 == 0 {
			origin = second.ID
		}
		name := fmt.Sprintf("%s/group-%02d/%s.txt", root, index, term)
		if err := s.Blobs.WriteConversationFile(ctx, "one", origin, term+" source", name, []byte("content"), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Blobs.Write(ctx, "one", "/"+term+".txt", []byte(term), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	workspace := func(id string) agentfs.Files {
		return agentfs.Files{Store: s.Blobs, Account: "one", WorkspaceOptions: s.workspaceOptions(job{account: "one", conversation: id, kind: "ordinary"})}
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
	search(first.ID, root+"/group-00", start.Next, true)
	if scoped := search(first.ID, root+"/group-00", "", false); len(scoped.Hits) != 1 || scoped.Next != "" {
		t.Fatalf("scoped search = %+v", scoped)
	}
	all := search(first.ID, agentfs.MountRoot, "", false)
	if len(all.Hits) != 12 || all.Hits[0].Path != "local://"+agentfs.SpaceRoot+"/"+term+".txt" || all.Next == "" {
		t.Fatalf("whole workspace search = %+v", all)
	}
	if remain := search(first.ID, agentfs.MountRoot, all.Next, false); len(remain.Hits) != 3 || remain.Next != "" {
		t.Fatalf("continued workspace search = %+v", remain)
	}
}
