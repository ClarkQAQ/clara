package agent

import (
	"context"
	"slices"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/pkg/model"
)

const homeGreetingsURI = "local://" + agentfs.HomeGreetingsPath

func TestResidentMaintainsHomeGreetingsOnRequest(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const greeting = "Ready to start?"
	const request = "Please add a new-chat greeting."
	s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), homeGreetingsURI, "one short plain-text greeting per line")
			requirePromptText(t, promptLayerText(call, model.MessageRoleUser), request)
			return webFixtureCall("write", promptJSON(map[string]string{"path": homeGreetingsURI, "content": greeting + "\n"})), nil
		}
		requirePromptText(t, memoryToolResult(t, call, "write"), "Successfully wrote", agentfs.HomeGreetingsPath)
		return residentTextStream(""), nil
	}}
	submitTest(t, s, chat.ID, request, "steer")
	turn := nextJob(t, s, chat.ID)
	if err := s.execute(ctx, turn, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	greetings, err := s.Blobs.ReadHomeGreetings(ctx, "one")
	if err != nil || !slices.Equal(greetings, []string{greeting}) {
		t.Fatalf("resident's greeting write did not reach the homepage: %q, %v", greetings, err)
	}
}

func TestTickResidentMaintainsHomeGreetingsWhenUseful(t *testing.T) {
	s, _, at := testAgentTickOwner(t)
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
		s.Model = &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
			switch step {
			case 1:
				requirePromptText(t, promptLayerText(call, model.MessageRoleUser), homeGreetingsURI, "You may review, add, or remove")
				return webFixtureCall("read", promptJSON(map[string]any{"path": homeGreetingsURI})), nil
			case 2:
				result := memoryToolResult(t, call, "read")
				requirePromptText(t, result, previous, keep)
				if tick.edit {
					return webFixtureCall("edit", promptJSON(map[string]any{"path": homeGreetingsURI, "edits": []map[string]string{{"oldText": previous + "\n", "newText": ""}, {"oldText": keep, "newText": keep + "\n" + added}}})), nil
				}
			}
			return residentTextStream(""), nil
		}}
		claim := requireTickClaim(t, s, tick.key, at)
		s.executeAgentTick(ctx, ctx, claim)
		status, err := s.ListAgentTicks(ctx, "one", 0)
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
