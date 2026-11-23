package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"clara-cloud/ent/agentcontext"
	"clara-cloud/internal/agent"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-code/pkg/model"
	"connectrpc.com/connect"
)

func TestGetConversationContextAccessAndPagination(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	ordinary, err := app.Agents.Create(ctx, "one", "\u4e0a\u4e0b\u6587\u6d4b\u8bd5", false)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := app.Agents.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	history := make([]model.Message, 52)
	for i := range history {
		history[i] = model.NewUserMessage(fmt.Sprintf("\u4e0a\u4e0b\u6587 #%d", i+1))
	}
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ordinary.ID, resident.ID} {
		if err := app.Auth.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(id)).SetHistory(raw).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		request := &v1.GetConversationContextRequest{Id: id}
		if _, err := app.GetConversationContext(ctx, preferenceRequest(request, fixture.token["two"])); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("cross-account context for %s: %v", id, err)
		}
		if _, err := app.GetConversationContext(ctx, connect.NewRequest(request)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("anonymous context for %s: %v", id, err)
		}
		read := func(request *v1.GetConversationContextRequest) *v1.GetConversationContextResponse {
			t.Helper()
			result, err := app.GetConversationContext(ctx, preferenceRequest(request, fixture.token["one"]))
			if err != nil {
				t.Fatal(err)
			}
			if result.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("context response can be cached: %v", result.Header())
			}
			return result.Msg
		}
		snapshot := read(request)
		if snapshot.Runtime.GetModel() != "demo" || snapshot.MessageCount != 52 ||
			len(snapshot.Messages) != 50 || snapshot.GetNextBefore() != 3 ||
			snapshot.Messages[0].Index != 3 || snapshot.Messages[49].Index != 52 {
			t.Fatalf("invalid first page: model %q, count %d, page size %d, next %d",
				snapshot.Runtime.GetModel(), snapshot.MessageCount, len(snapshot.Messages), snapshot.GetNextBefore())
		}
		older := &v1.GetConversationContextRequest{Id: id, Before: snapshot.NextBefore, Version: &snapshot.Version}
		page := read(older)
		if page.NextBefore != nil || len(page.Messages) != 2 || page.Messages[0].Index != 1 || page.Messages[1].Parts[0].Text != "\u4e0a\u4e0b\u6587 #2" {
			t.Fatalf("invalid older page: %v", page.Messages)
		}
		if err := app.Auth.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(id)).AddVersion(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.GetConversationContext(ctx, preferenceRequest(older, fixture.token["one"])); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("stale cursor for %s: %v", id, err)
		}
	}
}
