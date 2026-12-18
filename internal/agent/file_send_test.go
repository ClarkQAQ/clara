package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/pkg/model"
)

func TestOrdinaryTurnSendsFilesAcrossToolCalls(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "\u6587\u4ef6\u53d1\u9001", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Send(ctx, "one", chat.ID, "TURN_FILES_TEST", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	j := job{account: "one", conversation: chat.ID, turn: turn, kind: "ordinary"}
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.AttachmentNotNil()).Order(message.ByID()).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wanted := []struct {
		name, text string
	}{{"turn-first.txt", "first"}, {"turn-second.txt", "second"}}
	var links []string
	for _, row := range rows {
		if len(links) == len(wanted) {
			t.Fatal("unexpected third attachment")
		}
		file, err := MessageFile(row)
		if err != nil || file == nil || row.Body != "" {
			t.Fatalf("invalid attachment message: %+v, %v", row, err)
		}
		body, err := s.workspaceNamespace(job{account: "one", conversation: chat.ID}).Read(ctx, file.Path)
		expected := wanted[len(links)]
		if err != nil || file.Name != expected.name || string(body) != expected.text {
			t.Fatalf("unexpected attachment %q: %q (%v)", file.Name, body, err)
		}
		links = append(links, "["+file.Name+"](attachment:"+row.Key+")")
	}
	if len(links) != len(wanted) {
		t.Fatalf("got %d files, want %d", len(links), len(wanted))
	}
	countTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("message"), event.BodyNEQ("")))
	first, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("progress")).Select(event.FieldBody).String(ctx)
	if err != nil {
		t.Fatal(err)
	}
	final, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant"), message.AttachmentIsNil()).Select(message.FieldBody).String(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, links[0]) || !strings.Contains(final, links[1]) {
		t.Fatalf("missing links in progress or final reply: %q, %q", first, final)
	}
	fileTool := s.sendFileTool(j, func() string { return agentfs.DefaultCwd })
	if _, err := fileTool.Run(ctx, model.ToolCall{Input: `{"path":"turn-first.txt"}`}); !errors.Is(err, context.Canceled) {
		t.Fatalf("finished turn accepted file: %v", err)
	}
}
