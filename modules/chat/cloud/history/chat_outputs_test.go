package history_test

import (
	"errors"
	"io/fs"
	"net/url"
	"strings"
	"testing"

	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	links "clara/internal/selected/chat/cloud/attachments"
	chatlog "clara/internal/selected/chat/cloud/history"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

func TestProjectChatOutputs(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := agenttest.TestProject(t, s, "design")
	chat, err := s.Conversations.CreateInProject(ctx, "one", "design", false, project.ID, "")
	check(err)
	folder, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "inbox", "root")
	check(err)
	check(s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetChatFolderID(folder.ID).Exec(ctx))
	agenttest.SubmitTest(t, s, chat.ID, "deliver a report", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	j.Project, err = turnstate.ReadProject(ctx, s.DB.Client, "one", project.ID)
	check(err)
	state, err := s.Execution.Begin(ctx, j)
	check(err)
	n := s.Workspace.WorkspaceNamespace(j)
	cwd := func() string { return "local:///mnt/project-design" }
	tools := agentfs.Files{Store: n.Store, Account: n.Account, LocalRoot: n.Root, WorkspaceOptions: n.WorkspaceOptions, Cwd: cwd()}.Tools()
	written, err := tools.Write().Run(ctx, model.ToolCall{Input: `{"path":"local:///outputs/source.txt","content":"draft"}`})
	check(err)
	if written.IsError {
		t.Fatal(written.Content)
	}
	copied, err := tools.Copy().Run(ctx, model.ToolCall{Input: `{"from":"/outputs/source.txt","to":"local:///outputs/notes.txt"}`})
	check(err)
	if copied.IsError {
		t.Fatal(copied.Content)
	}
	copyNode, err := n.Stat(ctx, "/outputs/notes.txt")
	check(err)
	check(s.Blobs.Write(ctx, "one", "/inbox/notes.txt", []byte("original"), 0600, false, false))
	result, err := tools.Write().Run(ctx, model.ToolCall{Input: `{"path":"local:///outputs/report.txt","content":"report\n"}`})
	check(err)
	if result.IsError {
		t.Fatal(result.Content)
	}
	staged, err := n.Stat(ctx, "/outputs/report.txt")
	check(err)
	if _, err := s.Blobs.LibraryEntry(ctx, "one", staged.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpublished output visible: %v", err)
	}
	other := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: "other"}})
	if _, err := other.Stat(ctx, "/outputs/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpublished output visible to another chat: %v", err)
	}
	if err := n.Write(ctx, "/mnt/inbox/unrelated.txt", []byte("no"), 0600, false, false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("project write escaped workspace: %v", err)
	}
	check(n.Write(ctx, "/mnt/project-design/notes.txt", []byte("keep"), 0600, false, false))
	original, err := n.Stat(ctx, "/mnt/project-design/notes.txt")
	check(err)
	state.Final = "[report](local:///outputs/report.txt) [notes](/mnt/project-design/notes.txt) [copy](/outputs/notes.txt) [again](/outputs/report.txt) [external](https://example.org)"
	check(s.Execution.Finish(ctx, j, state, "completed", ""))
	reply := s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant")).OnlyX(ctx)
	rows := links.LocalLink.FindAllStringSubmatch(reply.Body, -1)
	if len(rows) != 4 || rows[0][1] != rows[3][1] || !strings.Contains(reply.Body, "https://example.org") {
		t.Fatalf("links: %s", reply.Body)
	}
	rows = rows[:3]
	want := []struct{ id, path, name string }{
		{staged.ID, "/inbox/report.txt", "report.txt"},
		{original.ID, "/project-design/notes.txt", "notes.txt"},
		{copyNode.ID, "/inbox/notes (1).txt", "notes (1).txt"},
	}
	if len(rows) != len(want) {
		t.Fatalf("attachments: %d", len(rows))
	}
	for i, item := range want {
		attached, err := url.PathUnescape(rows[i][1])
		check(err)
		node, err := s.Blobs.LibraryEntry(ctx, "one", item.id)
		check(err)
		if node.Path != item.path || blob.ChatFileID(attached) != item.id || !strings.HasSuffix(attached, "/"+item.name) {
			t.Fatalf("published %s via %s", node.Path, attached)
		}
	}
	if files, err := n.List(ctx, "/outputs"); err != nil || len(files) != 0 {
		t.Fatalf("staging directory after completion = %v, %v", files, err)
	}
}

func TestResidentChatOutputRetry(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "send output", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	n := s.Workspace.WorkspaceNamespace(j)
	if err := n.Write(ctx, "/outputs/result.txt", []byte("result"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	request := chatlog.SendOutput{Channel: "web", Attachments: []chatlog.SendAttachment{{Path: "local:///outputs/result.txt"}}}
	first, err := s.Messages.SendOutput(ctx, "one", chat.ID, j.Turn, "publish", request)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Messages.SendOutput(ctx, "one", chat.ID, j.Turn, "publish", request); err != nil || again != first {
		t.Fatalf("replayed send = %+v, %v", again, err)
	}
	files, err := s.Blobs.List(ctx, "one", blob.DefaultChatFolder)
	if err != nil || len(files) != 1 || files[0].Path != blob.DefaultChatFolder+"/result.txt" {
		t.Fatalf("resident output: %v, %v", files, err)
	}
}
