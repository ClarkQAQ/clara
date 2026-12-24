package agent

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/message"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/pkg/model"
)

func TestProjectChatOutputs(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := testProject(t, s, "design")
	chat, err := s.CreateInProject(ctx, "one", "design", false, project.ID, "")
	check(err)
	folder, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "inbox", "root")
	check(err)
	check(s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).SetChatFolderID(folder.ID).Exec(ctx))
	submitTest(t, s, chat.ID, "deliver a report", "steer")
	j := nextJob(t, s, chat.ID)
	j.project, err = readProject(ctx, s.DB.Client, "one", project.ID)
	check(err)
	state, err := s.begin(ctx, j)
	check(err)
	n := s.workspaceNamespace(j)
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
	shell := agentfs.CommandToolWithNamespace(n, nil, cwd, agentfs.CommandOptions{})
	result, err := shell.Run(ctx, model.ToolCall{Input: `{"cmd":"echo report > /outputs/report.txt"}`})
	check(err)
	if !strings.HasPrefix(result.Content, "Exit 0") {
		t.Fatal(result.Content)
	}
	staged, err := n.Stat(ctx, "/outputs/report.txt")
	check(err)
	if _, err := s.Blobs.LibraryEntry(ctx, "one", staged.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpublished output visible: %v", err)
	}
	other := s.workspaceNamespace(job{account: "one", conversation: "other"})
	if _, err := other.Stat(ctx, "/outputs/report.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpublished output visible to another chat: %v", err)
	}
	if err := n.Write(ctx, "/mnt/inbox/unrelated.txt", []byte("no"), 0600, false, false); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("project write escaped workspace: %v", err)
	}
	check(n.Write(ctx, "/mnt/project-design/notes.txt", []byte("keep"), 0600, false, false))
	original, err := n.Stat(ctx, "/mnt/project-design/notes.txt")
	check(err)
	send := s.sendFileTool(j, cwd)
	for _, path := range []string{"local:///outputs/report.txt", "notes.txt", "/outputs/notes.txt"} {
		out, err := send.Run(ctx, model.ToolCall{Input: `{"path":"` + path + `"}`})
		check(err)
		if out.IsError {
			t.Fatal(out.Content)
		}
	}
	rows, err := s.DB.Message.Query().Where(message.TurnIDEQ(j.turn), message.AttachmentNotNil()).Order(message.ByID()).All(ctx)
	check(err)
	want := []struct{ id, path, name string }{
		{staged.ID, "/inbox/report.txt", "report.txt"},
		{original.ID, "/project-design/notes.txt", "notes.txt"},
		{copyNode.ID, "/inbox/notes (1).txt", "notes (1).txt"},
	}
	if len(rows) != len(want) {
		t.Fatalf("attachments: %d", len(rows))
	}
	for i, item := range want {
		attached, err := MessageFile(rows[i])
		check(err)
		node, err := s.Blobs.LibraryEntry(ctx, "one", item.id)
		check(err)
		if node.Path != item.path || blob.ChatFileID(attached.Path) != item.id || attached.Name != item.name {
			t.Fatalf("published %s via %s", node.Path, attached.Path)
		}
	}
	if _, err := n.Stat(ctx, "/outputs/source.txt"); err != nil {
		t.Fatal(err)
	}
	check(s.finish(ctx, j, state, "completed", ""))
	if files, err := n.List(ctx, "/outputs"); err != nil || len(files) != 0 {
		t.Fatalf("staging directory after completion = %v, %v", files, err)
	}
}

func TestResidentChatOutputRetry(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "send output", "steer")
	j := nextJob(t, s, chat.ID)
	if _, err := s.begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	n := s.workspaceNamespace(j)
	if err := n.Write(ctx, "/outputs/result.txt", []byte("result"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	request := SendOutput{Channel: "web", Attachments: []SendAttachment{{Path: "local:///outputs/result.txt"}}}
	first, err := s.Clara.SendOutput(ctx, "one", chat.ID, j.turn, "publish", request)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Clara.SendOutput(ctx, "one", chat.ID, j.turn, "publish", request); err != nil || again != first {
		t.Fatalf("replayed send = %+v, %v", again, err)
	}
	files, err := s.Blobs.List(ctx, "one", blob.DefaultChatFolder)
	if err != nil || len(files) != 1 || files[0].Path != blob.DefaultChatFolder+"/result.txt" {
		t.Fatalf("resident output: %v, %v", files, err)
	}
}
