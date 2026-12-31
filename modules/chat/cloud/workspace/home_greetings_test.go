package workspace_test

import (
	"context"
	"slices"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

const homeGreetingsURI = "local://" + agentfs.HomeGreetingsPath

func TestResidentMaintainsHomeGreetingsOnRequest(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const greeting = "Ready to start?"
	const request = "Please add a new-chat greeting."
	s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), homeGreetingsURI, "one short plain-text greeting per line")
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), request)
			return agenttest.WebFixtureCall("write", host.PromptJSON(map[string]string{"path": homeGreetingsURI, "content": greeting + "\n"})), nil
		}
		agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, "write"), "Successfully wrote", agentfs.HomeGreetingsPath)
		return agenttest.ResidentTextStream(""), nil
	}}
	agenttest.SubmitTest(t, s, chat.ID, request, "steer")
	turn := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Execute(ctx, turn, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	greetings, err := s.Blobs.ReadHomeGreetings(ctx, "one")
	if err != nil || !slices.Equal(greetings, []string{greeting}) {
		t.Fatalf("resident's greeting write did not reach the homepage: %q, %v", greetings, err)
	}
}

func TestTickResidentMaintainsHomeGreetingsWhenUseful(t *testing.T) {
	s, _, at := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	const previous, keep, added = "Old greeting", "Keep this greeting", "Ready when you are"
	scope := s.Blobs.Scope(blob.HomeGreetings)
	if err := scope.Write(ctx, "one", blob.HomeGreetingsPath, []byte(previous+"\n"+keep+"\n"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	at += s.Limits().TickInterval.Milliseconds()
	for _, tick := range []struct {
		key  string
		edit bool
	}{
		{key: "read-home-greetings"},
		{key: "edit-home-greetings", edit: true},
	} {
		s.Model = &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
			switch step {
			case 1:
				agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleUser), homeGreetingsURI, "You may review, add, or remove")
				return agenttest.WebFixtureCall("read", host.PromptJSON(map[string]any{"path": homeGreetingsURI})), nil
			case 2:
				result := agenttest.MemoryToolResult(t, call, "read")
				agenttest.RequirePromptText(t, result, previous, keep)
				if tick.edit {
					return agenttest.WebFixtureCall("edit", host.PromptJSON(map[string]any{"path": homeGreetingsURI, "edits": []map[string]string{{"oldText": previous + "\n", "newText": ""}, {"oldText": keep, "newText": keep + "\n" + added}}})), nil
				}
			}
			return agenttest.ResidentTextStream(""), nil
		}}
		claim := agenttest.RequireTickClaim(t, s, tick.key, at)
		s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
		status, err := s.Subscriptions.List(ctx, "one", 0)
		if err != nil || len(status.Runs) == 0 {
			t.Fatalf("expected a greeting tick run: %+v, %v", status, err)
		}
		wantState, wantGreetings := "discarded", []string{previous, keep}
		if tick.edit {
			wantState, wantGreetings = "committed", []string{keep, added}
		}
		if got := status.Runs[0].State; got != wantState {
			t.Fatalf("greeting tick state = %q, want %q", got, wantState)
		}
		greetings, err := s.Blobs.ReadHomeGreetings(ctx, "one")
		if err != nil || !slices.Equal(greetings, wantGreetings) {
			t.Fatalf("greetings after tick = %q, want %q: %v", greetings, wantGreetings, err)
		}
		at = status.NextAt
	}
}
