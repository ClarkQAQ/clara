package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestSSHSearchReusesConnection(t *testing.T) {
	var connections atomic.Int32
	s, root, _ := setupAgentSSHWorkspace(t, func() { connections.Add(1) })
	dir := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nested.txt"), []byte("remote match"), 0600); err != nil {
		t.Fatal(err)
	}
	location := agentfs.Target{Scheme: "sftp", Alias: "fixture", Path: root}.String()
	files := s.runWorkspaceFiles(job{account: "one", kind: "clara"}, func() string { return location }).Tools()
	for _, test := range []struct {
		item        tool.Tool
		input, want string
	}{
		{files.Glob(), `{"pattern":"**/*.txt"}`, "/a/b/nested.txt"},
		{files.Grep(), `{"query":"remote"}`, "/a/b/nested.txt:1:remote match"},
		{files.Glob(), `{"pattern":"**/*missing*"}`, "No matching files."},
		{files.Grep(), `{"query":"remote","limit":1}`, "Continue with offset=1"},
		{files.Grep(), `{"query":"remote","offset":1}`, "/a/b/nested.txt:1:remote match"},
	} {
		before := connections.Load()
		result, err := test.item.Run(t.Context(), model.ToolCall{Input: test.input})
		if err != nil || result.IsError || !strings.Contains(result.Content, test.want) {
			t.Fatalf("%s: %+v, %v", test.input, result, err)
		}
		if n := connections.Load() - before; n != 1 {
			t.Errorf("%s opened %d SSH connections, want one", test.input, n)
		}
	}
}

func TestResidentSSHGlobReceivesSteeredAttachment(t *testing.T) {
	ctx := t.Context()
	connected, resume := make(chan struct{}), make(chan struct{})
	s, remoteRoot, _ := setupAgentSSHWorkspace(t, sync.OnceFunc(func() {
		close(connected)
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}))
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	cwd := agentfs.Target{Scheme: "sftp", Alias: "fixture", Path: remoteRoot}
	if err := s.DB.Conversation.UpdateOneID(chat.ID).SetCwd(cwd.String()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	submit := func(text, path string) string {
		t.Helper()
		if err := s.Blobs.Write(ctx, "one", path, []byte("id\tname\n1\ttest\n"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
		sent, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: text, Paths: []string{path}, Mode: "steer"})
		if err != nil {
			t.Fatal(err)
		}
		return "local://" + submittedFilePath(t, s, sent.MessageID, 0)
	}
	first := submit("Find the workspace file.", "/aliases.tsv")
	j := nextJob(t, s, chat.ID)
	replies := []model.StreamResponse{
		knowledgeFixtureCall(t, "glob", map[string]any{"pattern": "**/*.txt"}),
		knowledgeFixtureCall(t, "grep", map[string]any{"path": "/files", "query": "test"}),
		knowledgeFixtureCall(t, "message_send", map[string]any{"channel": "web", "text": "Found workspace.txt."}),
	}
	capture := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step > len(replies) {
			return residentTextStream(""), nil
		}
		return replies[step-1], nil
	}}
	s.Model = capture
	done := make(chan error, 1)
	go func() { done <- s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply) }()
	select {
	case <-connected:
	case err := <-done:
		t.Fatalf("turn ended before the search: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("remote search did not start")
	}
	second := submit("", "/events.tsv")
	close(resume)
	finishedRun(t, done)

	saved, err := s.DB.Run.Get(ctx, j.turn)
	if err != nil || saved.State != run.StateCompleted || len(capture.calls) != 4 {
		t.Fatalf("expected a completed turn in four model calls, got %d calls, %v, %v", len(capture.calls), saved, err)
	}
	requirePromptText(t, promptLayerText(capture.calls[0], model.MessageRoleUser), "Find the workspace file.", first)
	requirePromptText(t, memoryToolResult(t, capture.calls[1], "glob"), "workspace.txt")
	user := promptLayerText(capture.calls[1], model.MessageRoleUser)
	for _, uri := range []string{first, second} {
		if got := strings.Count(user, uri); got != 1 {
			t.Fatalf("attachment %q occurrences = %d, want 1", uri, got)
		}
	}
	requirePromptText(t, memoryToolResult(t, capture.calls[2], "grep"), "aliases.tsv:2:", "events.tsv:2:")
	requirePromptText(t, memoryToolResult(t, capture.calls[3], "message_send"), "delivered")
}
