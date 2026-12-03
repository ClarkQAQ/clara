package server

import (
	"testing"

	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func TestPersonalAgentAvatarPresetRPC(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		fixture, client := testConversationStreams(t, store)
		ctx := t.Context()
		token := fixture.token["one"]
		request := preferenceRequest(&v1.GetClaraRequest{}, token)
		initial, err := client.GetClara(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		id := initial.Msg.GetPresentation().GetId()
		removedPreset := "preset:clara/gentle"
		for _, test := range []struct{ stored, want string }{
			{removedPreset, "preset:clara/face"},
			{"preset:personal-agent/unknown", "preset:clara/face"},
			{"preset:personal-agent/star", "preset:personal-agent/star"},
			{"/avatars/clara.png", "/avatars/clara.png"},
			{"", ""},
		} {
			if err := store.Conversation.UpdateOneID(id).SetAvatarPath(test.stored).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			response, err := client.GetClara(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if got := response.Msg.GetPresentation().GetAvatarPath(); got != test.want {
				t.Errorf("avatar for %q = %q, want %q", test.stored, got, test.want)
			}
		}
		_, err = client.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{
			Id: id, AvatarPath: &removedPreset,
		}, token))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("saving removed avatar: %v", err)
		}
	})
}
