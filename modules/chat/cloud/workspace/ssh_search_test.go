package workspace_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

func TestSSHSearchRunsOnRemoteHost(t *testing.T) {
	var connections atomic.Int32
	s, root, _ := agenttest.SetupAgentSSHWorkspace(t, func() { connections.Add(1) })
	location := agentfs.Target{Scheme: "sftp", Alias: "fixture", Path: root}.String()
	_, tools := s.Workspace.WorkspaceTools(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "clara"}}, agentfs.DefaultCwd)
	shell := agenttest.KnowledgeFixtureTool(t, tools, "shell")
	for _, test := range []struct{ command, want string }{
		{"find . -name '*.txt'", "./workspace.txt"},
		{"grep -n remote *.txt", "workspace.txt:1:remote agent fixture"},
	} {
		before := connections.Load()
		args, err := json.Marshal(map[string]string{"command": test.command, "cwd": location})
		if err != nil {
			t.Fatal(err)
		}
		result, err := shell.Run(t.Context(), model.ToolCall{Input: string(args)})
		if err != nil || result.IsError || !strings.Contains(result.Content, test.want) {
			t.Fatalf("%s: %+v, %v", test.command, result, err)
		}
		if n := connections.Load() - before; n != 1 {
			t.Errorf("%s opened %d SSH connections, want one", test.command, n)
		}
	}
}

func TestResidentSSHShellReceivesSteeredAttachment(t *testing.T) {
	ctx := t.Context()
	connected, resume := make(chan struct{}), make(chan struct{})
	s, remoteRoot, _ := agenttest.SetupAgentSSHWorkspace(t, sync.OnceFunc(func() {
		close(connected)
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}))
	chat, err := s.Conversations.Ensure(ctx, "one")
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
		sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: text, Paths: []string{path}, Mode: "steer"})
		if err != nil {
			t.Fatal(err)
		}
		return "local://" + agenttest.SubmittedFilePath(t, s, sent.MessageID, 0)
	}
	first := submit("Find the workspace file.", "/aliases.tsv")
	j := agenttest.NextJob(t, s, chat.ID)
	replies := []model.StreamResponse{
		agenttest.KnowledgeFixtureCall(t, "shell", map[string]any{"command": "find . -name '*.txt'", "cwd": cwd.String()}),
		agenttest.KnowledgeFixtureCall(t, "clara__library__search", map[string]any{"path": "/files", "query": "test"}),
		agenttest.KnowledgeFixtureCall(t, "clara__message__send", map[string]any{"channel": "web", "text": "Found workspace.txt."}),
	}
	capture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step > len(replies) {
			return agenttest.ResidentTextStream(""), nil
		}
		return replies[step-1], nil
	}}
	s.Model = capture
	done := make(chan error, 1)
	go func() { done <- s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply) }()
	select {
	case <-connected:
	case err := <-done:
		t.Fatalf("turn ended before the search: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("remote search did not start")
	}
	second := submit("", "/events.tsv")
	close(resume)
	agenttest.FinishedRun(t, done)

	saved, err := s.DB.Run.Get(ctx, j.Turn)
	if err != nil || saved.State != run.StateCompleted || len(capture.Calls) != 4 {
		t.Fatalf("expected a completed turn in four model calls, got %d calls, %v, %v", len(capture.Calls), saved, err)
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(capture.Calls[0], model.MessageRoleUser), "Find the workspace file.", first)
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[1], "shell"), "workspace.txt")
	user := agenttest.PromptLayerText(capture.Calls[1], model.MessageRoleUser)
	for _, uri := range []string{first, second} {
		if got := strings.Count(user, uri); got != 1 {
			t.Fatalf("attachment %q occurrences = %d, want 1", uri, got)
		}
	}
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[2], "clara__library__search"), "aliases.tsv:2:", "events.tsv:2:")
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, capture.Calls[3], "clara__message__send"), "delivered")
}
