package server

import (
	"log/slog"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	knowledge "clara/internal/selected/knowledge/cloud"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestResidentMessagePreservesKnowledgeSelection(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
	app.Agents.Knowledge = app.Knowledge
	ctx := t.Context()
	resident, err := app.endpoints().GetClara(ctx, wikiRequest(fixture, "one", &v1.GetClaraRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	id := resident.Msg.Presentation.Id
	space, err := app.Blobs.CreateLibraryNode(ctx, "one", "folder", "Clara \u8d44\u6599", "root")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: space.ID, Title: "\u8d44\u6599\u9875"})
	if err != nil {
		t.Fatal(err)
	}
	ref := &v1.KnowledgeReference{PageId: page.ID}
	request := &v1.SendClaraMessageRequest{Id: id, Text: "\u8bfb\u4e00\u4e0b\u8fd9\u4efd\u8d44\u6599", RequestId: "resident-knowledge",
		KnowledgeReferences: []*v1.KnowledgeReference{ref}, KnowledgeContext: ref}
	first, err := app.endpoints().SendClaraMessage(ctx, wikiRequest(fixture, "one", request))
	if err != nil {
		t.Fatal(err)
	}
	timeline, err := app.endpoints().GetClaraTimeline(ctx, wikiRequest(fixture, "one", &v1.GetClaraTimelineRequest{Id: id}))
	if err != nil || len(timeline.Msg.Messages) != 1 || !proto.Equal(timeline.Msg.Messages[0].KnowledgeContext, ref) ||
		len(timeline.Msg.Messages[0].KnowledgeReferences) != 1 || !proto.Equal(timeline.Msg.Messages[0].KnowledgeReferences[0], ref) {
		t.Fatalf("Clara forwarding lost selection: %v, %v", timeline, err)
	}
	meta, _ := structpb.NewStruct(map[string]any{"context": map[string]any{"kind": "knowledge", "spaceId": space.ID, "pageId": page.ID}})
	if _, err := app.endpoints().UpdateConversation(ctx, wikiRequest(fixture, "one", &v1.UpdateConversationRequest{Id: id, MetaPatch: meta})); err != nil {
		t.Fatal(err)
	}
	if _, err := app.endpoints().SendClaraMessage(ctx, wikiRequest(fixture, "one", &v1.SendClaraMessageRequest{Id: id, Text: "\u7a0d\u540e\u518d\u8bfb", RequestId: "resident-context-queued", Mode: "queue"})); err != nil {
		t.Fatal(err)
	}
	patch, _ := structpb.NewStruct(map[string]any{"context": nil})
	if _, err := app.endpoints().UpdateConversation(ctx, wikiRequest(fixture, "one", &v1.UpdateConversationRequest{Id: id, MetaPatch: patch})); err != nil {
		t.Fatal(err)
	}
	queue, err := app.endpoints().GetMessageQueue(ctx, wikiRequest(fixture, "one", &v1.GetMessageQueueRequest{Id: id}))
	if err != nil || len(queue.Msg.Queue.Messages) != 1 || !proto.Equal(queue.Msg.Queue.Messages[0].KnowledgeContext, ref) {
		t.Fatalf("Clara queue context was not frozen: %v, %v", queue, err)
	}
	retry, err := app.endpoints().SendClaraMessage(ctx, wikiRequest(fixture, "one", request))
	if err != nil || retry.Msg.MessageId != first.Msg.MessageId {
		t.Fatalf("Clara knowledge retry: %v, %v", retry, err)
	}
}
