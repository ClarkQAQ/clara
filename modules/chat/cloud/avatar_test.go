package conversation_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
)

func TestClaraAvatarValidationAndPersistence(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	clara, err := s.Conversations.Create(ctx, "one", "Clara", true)
	if err != nil {
		t.Fatal(err)
	}
	if clara.AvatarPath != msgcontract.ClaraFaceAvatar {
		t.Fatalf("new Clara avatar: %q", clara.AvatarPath)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	name := "/avatars/clara.png"
	if err := s.Blobs.Write(ctx, "one", name, picture.Bytes(), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	updated, err := s.Conversations.SetPresentation(ctx, "one", clara.ID, chats.Presentation{AvatarPath: &name})
	if err != nil || updated.AvatarPath != name {
		t.Fatalf("save avatar: %+v %v", updated, err)
	}
	reloaded, err := s.Conversations.Create(ctx, "one", "", true)
	if err != nil || reloaded.AvatarPath != name {
		t.Fatalf("avatar not persisted: %+v %v", reloaded, err)
	}
	other, err := s.Conversations.Create(ctx, "two", "Other", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SetPresentation(ctx, "two", other.ID, chats.Presentation{AvatarPath: &name}); err == nil {
		t.Fatal("accepted another account's avatar")
	}
	invalid := "/avatars/not-image.png"
	if err := s.Blobs.Write(ctx, "one", invalid, []byte("not an image"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SetPresentation(ctx, "one", clara.ID, chats.Presentation{AvatarPath: &invalid}); err == nil {
		t.Fatal("accepted invalid image")
	}
	for _, preset := range []string{
		msgcontract.ClaraFaceAvatar,
		"preset:personal-agent/star", "preset:personal-agent/moon", "preset:personal-agent/cloud", "preset:personal-agent/flower",
		"preset:personal-agent/rabbit", "preset:personal-agent/cat", "preset:personal-agent/headphones", "preset:personal-agent/glasses",
	} {
		name = preset
		updated, err = s.Conversations.SetPresentation(ctx, "one", clara.ID, chats.Presentation{AvatarPath: &name})
		if err != nil || updated.AvatarPath != name {
			t.Fatalf("save preset %s: %+v %v", preset, updated, err)
		}
		reloaded, err = s.Conversations.Create(ctx, "one", "", true)
		if err != nil || reloaded.AvatarPath != name {
			t.Fatalf("preset not persisted: %+v %v", reloaded, err)
		}
	}
	for _, name := range []string{
		"preset:clara/gentle", "preset:clara/happy", "preset:clara/shy",
		"preset:clara/surprised", "preset:clara/wink", "preset:clara/sleepy",
		"preset:clara/unknown", "preset:clara/../happy", "preset:personal-agent/unknown", "https://example.com/avatar.png",
	} {
		if _, err := s.Conversations.SetPresentation(ctx, "one", clara.ID, chats.Presentation{AvatarPath: &name}); err == nil {
			t.Fatalf("accepted invalid preset: %s", name)
		}
	}
	ordinary, err := s.Conversations.Create(ctx, "one", "Chat", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SetPresentation(ctx, "one", ordinary.ID, chats.Presentation{AvatarPath: &name}); err == nil {
		t.Fatal("accepted avatar on ordinary conversation")
	}
	name = ""
	updated, err = s.Conversations.SetPresentation(ctx, "one", clara.ID, chats.Presentation{AvatarPath: &name})
	if err != nil || updated.AvatarPath != "" {
		t.Fatalf("remove avatar: %v", err)
	}
	reloaded, err = s.Conversations.Create(ctx, "one", "", true)
	if err != nil || reloaded.AvatarPath != "" {
		t.Fatalf("default overwrote removed avatar: %+v %v", reloaded, err)
	}
}
