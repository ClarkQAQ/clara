package server

import (
	"context"
	"testing"
	"time"

	"clara-cloud/internal/db/entstore"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestConversationMetadataRPCAndWorkspace(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		fixture, client := testConversationStreams(t, store)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		token := fixture.token["one"]
		stream, err := client.WatchConversationWorkspace(ctx, preferenceRequest(&v1.WatchConversationWorkspaceRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		_ = receiveStream(t, stream)
		meta, err := structpb.NewStruct(map[string]any{"extension": map[string]any{"unknown": "retained", "values": []any{1.0, true}}})
		if err != nil {
			t.Fatal(err)
		}
		created, err := client.CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{RequestId: "meta-rpc", Meta: meta}, token))
		if err != nil || !proto.Equal(created.Msg.GetConversation().GetMeta(), meta) {
			t.Fatalf("create metadata roundtrip: %v, %v", created, err)
		}
		changes := receiveStream(t, stream).GetChanges()
		if len(changes.GetUpserts()) != 1 || !proto.Equal(changes.Upserts[0].GetConversation().GetMeta(), meta) {
			t.Fatalf("workspace metadata creation: %v", changes)
		}
		patch, _ := structpb.NewStruct(map[string]any{"extension": map[string]any{"unknown": nil, "next": 2.0}})
		updated, err := client.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: created.Msg.Conversation.Id, MetaPatch: patch}, token))
		if err != nil {
			t.Fatal(err)
		}
		expected, _ := structpb.NewStruct(map[string]any{"extension": map[string]any{"values": []any{1.0, true}, "next": 2.0}})
		if !proto.Equal(updated.Msg.Conversation.Meta, expected) {
			t.Fatalf("metadata merge: %v", updated.Msg.Conversation.Meta)
		}
		changes = receiveStream(t, stream).GetChanges()
		if len(changes.GetUpserts()) != 1 || !proto.Equal(changes.Upserts[0].GetConversation().GetMeta(), expected) {
			t.Fatalf("workspace metadata update: %v", changes)
		}
		retried, err := client.CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{RequestId: "meta-rpc", Meta: meta}, token))
		if err != nil || retried.Msg.Conversation.Id != created.Msg.Conversation.Id || !proto.Equal(retried.Msg.Conversation.Meta, expected) {
			t.Fatalf("RPC creation retry after patch: %v, %v", retried, err)
		}
	})
}
