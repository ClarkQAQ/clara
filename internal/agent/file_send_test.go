package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara-cloud/internal/agentfs"
	"clara-code/pkg/model"
)

func TestOrdinaryTurnSendsFilesAcrossToolCalls(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "文件发送", false)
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
	rows, err := s.DB.QueryContext(ctx, `SELECT id,body FROM messages WHERE turn_id=? AND role='attachment' ORDER BY sequence`, turn)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	wanted := []struct {
		name, text string
	}{{"turn-first.txt", "first"}, {"turn-second.txt", "second"}}
	var links []string
	for rows.Next() {
		if len(links) == len(wanted) {
			t.Fatal("unexpected third attachment")
		}
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			t.Fatal(err)
		}
		var file attachment
		if err := json.Unmarshal([]byte(raw), &file); err != nil {
			t.Fatal(err)
		}
		body, err := s.Blobs.Read(ctx, "one", file.Path)
		expected := wanted[len(links)]
		if err != nil || file.Name != expected.name || string(body) != expected.text {
			t.Fatalf("unexpected attachment %q: %q (%v)", file.Name, body, err)
		}
		links = append(links, "["+file.Name+"](attachment:"+key+")")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(links) != len(wanted) {
		t.Fatalf("got %d files, want %d", len(links), len(wanted))
	}
	var first, final string
	if err := s.DB.QueryRowContext(ctx, `SELECT body FROM events WHERE turn_id=? AND kind='progress'`, turn).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT body FROM messages WHERE turn_id=? AND role='assistant'`, turn).Scan(&final); err != nil {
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
