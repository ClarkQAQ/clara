package attachments_test

import (
	"strings"
	"testing"

	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	links "clara/internal/selected/chat/cloud/attachments"
	"clara/internal/selected/chat/cloud/checkpoint"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func TestOrdinaryTurnSendsFilesAcrossToolCalls(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat, err := s.Conversations.Create(ctx, "one", "\u6587\u4ef6\u53d1\u9001", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", chat.ID, "TURN_FILES_TEST", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: chat.ID, Turn: turn, Kind: "ordinary"}}
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant")).OnlyX(ctx)
	links := links.LocalLink.FindAllStringSubmatch(row.Body, -1)
	if len(links) != 2 || row.Attachment != nil {
		t.Fatal(row.Body)
	}
	state, err := checkpoint.ReadRunCheckpoint(ctx, s.DB.Client, chat.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := state.History[len(state.History)-1]
	part, ok := model.AsMessagePart[model.TextPart](last.Content[len(last.Content)-1])
	if !ok || part.Text != row.Body {
		t.Fatalf("context and reply differ: %q vs %q", part.Text, row.Body)
	}
	for i, expected := range []string{"first", "second"} {
		path := links[i][1]
		data, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, path)
		if err != nil || string(data) != expected || !strings.HasPrefix(path, "/files/") {
			t.Fatalf("%s: %s, %v", path, data, err)
		}
	}
}

func TestDemoFailedWriteOmitsFileLink(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "HTML_FILE_TEST", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	row := s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant")).OnlyX(ctx)
	if !strings.Contains(row.Body, "could not be written") || links.LocalLink.MatchString(row.Body) {
		t.Fatal(row.Body)
	}
}

func TestFileLinkExamplesRemainLiteral(t *testing.T) {
	example := "[file](/outputs/sample.txt)"
	content := "~~~md\n" + example + "\n~~~\n\x60" + example + "\x60 and "
	got := links.RewriteFileLinks(content+example, func(string) string { return "](/files/id/sample.txt)" })
	if got != content+"[file](/files/id/sample.txt)" {
		t.Fatal(got)
	}
}
