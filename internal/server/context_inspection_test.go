package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/pkg/model"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

type contextInspectionModel struct{ demo.Fixture }

func (contextInspectionModel) ModelLimits() (int64, int64, []string) { return 32768, 4096, nil }

func TestGetConversationContextAccessAndPagination(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, contextInspectionModel{}, 1, slog.Default()).Services
	ordinary, err := app.Agents.Conversations.Create(ctx, "one", "\u4e0a\u4e0b\u6587\u6d4b\u8bd5", false)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := app.Agents.Conversations.Ensure(ctx, "one")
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
	for _, chat := range []struct {
		id   string
		kind run.Kind
	}{{ordinary.ID, run.KindOrdinary}, {resident.ID, run.KindClara}} {
		id := chat.id
		if err := app.Auth.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(id)).SetHistory(raw).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		runID := id + "-finished"
		if err := app.Auth.DB.Run.Create().SetID(runID).SetConversationID(id).SetKind(chat.kind).
			SetSequence(1).SetState(run.StateCompleted).SetStartedAt(1).SetFinishedAt(2).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := app.Auth.DB.AgentContextRunUsage.Create().SetConversationID(id).SetRunID(runID).
			SetCalls(1).SetReportedCalls(1).SetInputTokens(15).SetOutputTokens(2).SetTotalTokens(17).
			SetCacheReadTokens(5).SetCacheReportedCalls(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		request := &v1.GetConversationContextRequest{Id: id}
		summaryRequest := &v1.GetConversationContextRequest{Id: id, SummaryOnly: true}
		for _, request := range []*v1.GetConversationContextRequest{request, summaryRequest} {
			if _, err := app.endpoints().GetConversationContext(ctx, preferenceRequest(request, fixture.token["two"])); connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("cross-account context for %s: %v", id, err)
			}
			if _, err := app.endpoints().GetConversationContext(ctx, connect.NewRequest(request)); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("anonymous context for %s: %v", id, err)
			}
		}
		read := func(request *v1.GetConversationContextRequest) *v1.GetConversationContextResponse {
			t.Helper()
			result, err := app.endpoints().GetConversationContext(ctx, preferenceRequest(request, fixture.token["one"]))
			if err != nil {
				t.Fatal(err)
			}
			if result.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("context response can be cached: %v", result.Header())
			}
			return result.Msg
		}
		snapshot := read(request)
		if len(snapshot.Injections) == 0 || snapshot.Injections[0].Group != "core" ||
			snapshot.Injections[0].GetBefore() != 1 || snapshot.Injections[0].Operation != "add" ||
			snapshot.Prompts[0].Group != "core" || snapshot.Prompts[0].Operation != "" {
			t.Fatal("active prompt and initial injection were not returned separately")
		}
		if snapshot.Runtime.GetModel() != "demo" || snapshot.MessageCount != 52 ||
			len(snapshot.Prompts) == 0 || len(snapshot.Tools) == 0 ||
			len(snapshot.Messages) != 50 || snapshot.GetNextBefore() != 3 ||
			snapshot.Messages[0].Index != 3 || snapshot.Messages[49].Index != 52 {
			t.Fatalf("invalid first page: model %q, count %d, page size %d, next %d",
				snapshot.Runtime.GetModel(), snapshot.MessageCount, len(snapshot.Messages), snapshot.GetNextBefore())
		}
		summary := read(summaryRequest)
		if summary.CapturedAt == 0 || summary.Version != snapshot.Version || summary.MessageCount != snapshot.MessageCount ||
			summary.Runtime.GetContextLimit() != 32768 || summary.Runtime.GetEstimatedInputTokens() <= 0 ||
			!proto.Equal(summary.Runtime, snapshot.Runtime) || summary.RecentUsage.GetCacheReadTokens() != 5 ||
			!proto.Equal(summary.RecentUsage, snapshot.RecentUsage) {
			t.Fatalf("summary metrics differ from the first page: %v", summary)
		}
		if len(summary.Prompts)+len(summary.Injections)+len(summary.Messages)+len(summary.Tools) != 0 || summary.NextBefore != nil || summary.Truncated {
			t.Fatalf("summary included previews or pagination: %v", summary)
		}
		for _, cursor := range []*v1.GetConversationContextRequest{
			{Id: id, SummaryOnly: true, Before: snapshot.NextBefore},
			{Id: id, SummaryOnly: true, Version: &snapshot.Version},
			{Id: id, SummaryOnly: true, Before: snapshot.NextBefore, Version: &snapshot.Version},
		} {
			if _, err := app.endpoints().GetConversationContext(ctx, preferenceRequest(cursor, fixture.token["one"])); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("summary accepted a pagination field for %s: %v", id, err)
			}
		}
		older := &v1.GetConversationContextRequest{Id: id, Before: snapshot.NextBefore, Version: &snapshot.Version}
		page := read(older)
		if len(page.Injections)+len(page.Prompts) != 0 {
			t.Fatal("message pagination repeated the first-page prompt journal")
		}
		if page.NextBefore != nil || len(page.Messages) != 2 || page.Messages[0].Index != 1 || page.Messages[1].Parts[0].Text != "\u4e0a\u4e0b\u6587 #2" {
			t.Fatalf("invalid older page: %v", page.Messages)
		}
		if err := app.Auth.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(id)).AddVersion(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().GetConversationContext(ctx, preferenceRequest(older, fixture.token["one"])); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("stale cursor for %s: %v", id, err)
		}
	}
}
