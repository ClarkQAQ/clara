package server

import (
	"log/slog"
	"testing"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/knowledge"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestResidentMessagePreservesKnowledgeSelection(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	app.Agents.Knowledge = app.Knowledge
	ctx := t.Context()
	resident, err := app.GetClara(ctx, wikiRequest(fixture, "one", &v1.GetClaraRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	id := resident.Msg.Presentation.Id
	space, err := app.Knowledge.CreateSpace(ctx, "one", "Clara 资料", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{Title: "资料页"})
	if err != nil {
		t.Fatal(err)
	}
	ref := &v1.KnowledgeReference{SpaceId: space.ID, PageId: page.ID}
	request := &v1.SendClaraMessageRequest{Id: id, Text: "读一下这份资料", RequestId: "resident-knowledge",
		KnowledgeReferences: []*v1.KnowledgeReference{ref}, KnowledgeContext: ref}
	first, err := app.SendClaraMessage(ctx, wikiRequest(fixture, "one", request))
	if err != nil {
		t.Fatal(err)
	}
	timeline, err := app.GetClaraTimeline(ctx, wikiRequest(fixture, "one", &v1.GetClaraTimelineRequest{Id: id}))
	if err != nil || len(timeline.Msg.Messages) != 1 || !proto.Equal(timeline.Msg.Messages[0].KnowledgeContext, ref) ||
		len(timeline.Msg.Messages[0].KnowledgeReferences) != 1 || !proto.Equal(timeline.Msg.Messages[0].KnowledgeReferences[0], ref) {
		t.Fatalf("Clara forwarding lost selection: %v, %v", timeline, err)
	}
	meta, _ := structpb.NewStruct(map[string]any{"context": map[string]any{"kind": "knowledge", "spaceId": space.ID, "pageId": page.ID}})
	if _, err := app.UpdateConversation(ctx, wikiRequest(fixture, "one", &v1.UpdateConversationRequest{Id: id, MetaPatch: meta})); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SendClaraMessage(ctx, wikiRequest(fixture, "one", &v1.SendClaraMessageRequest{Id: id, Text: "稍后再读", RequestId: "resident-context-queued", Mode: "queue"})); err != nil {
		t.Fatal(err)
	}
	patch, _ := structpb.NewStruct(map[string]any{"context": nil})
	if _, err := app.UpdateConversation(ctx, wikiRequest(fixture, "one", &v1.UpdateConversationRequest{Id: id, MetaPatch: patch})); err != nil {
		t.Fatal(err)
	}
	queue, err := app.GetMessageQueue(ctx, wikiRequest(fixture, "one", &v1.GetMessageQueueRequest{Id: id}))
	if err != nil || len(queue.Msg.Queue.Messages) != 1 || !proto.Equal(queue.Msg.Queue.Messages[0].KnowledgeContext, ref) {
		t.Fatalf("Clara queue context was not frozen: %v, %v", queue, err)
	}
	retry, err := app.SendClaraMessage(ctx, wikiRequest(fixture, "one", request))
	if err != nil || retry.Msg.MessageId != first.Msg.MessageId {
		t.Fatalf("Clara knowledge retry: %v, %v", retry, err)
	}
}
