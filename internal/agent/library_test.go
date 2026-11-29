package agent

import (
	"encoding/json"
	"testing"

	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/wire"
)

func TestResidentSpecialAttachmentIsSnapshottedAndIdempotent(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, resident.ID, "send a sticker", "steer")
	j := nextJob(t, s, resident.ID)
	if _, err := s.begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	stickers := s.Blobs.Scope(blob.Stickers)
	if err := stickers.Write(ctx, "one", "/fun.png", []byte("original"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").
		SetPlatform(channelbinding.PlatformTelegram).SetPeer("peer").SetCredential([]byte{1}).
		SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	in := SendOutput{Channel: "telegram", Attachments: []SendAttachment{{Path: "local:///mnt/stickers/fun.png"}}}
	result, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "sticker-call", in)
	if err != nil || result.Status != "pending" {
		t.Fatalf("send result: %+v %v", result, err)
	}
	delivery, err := s.DB.ChannelDelivery.Query().Where(channeldelivery.MessageIDEQ(result.ID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw := delivery.Files
	if delivery.BindingID != "telegram" || delivery.Sequence != 1 {
		t.Fatalf("outbound delivery: %+v", delivery)
	}
	var files []MessageAttachment
	if err := json.Unmarshal(raw, &files); err != nil || len(files) != 1 || files[0].Name != "fun.png" {
		t.Fatalf("outbound files: %s %v", raw, err)
	}
	if err := stickers.Remove(ctx, "one", "/fun.png", false); err != nil {
		t.Fatal(err)
	}
	in.Attachments[0].Path = "/mnt/stickers/fun.png"
	retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "sticker-call", in)
	if err != nil || retry != result {
		t.Fatalf("retry after deletion: %+v %v", retry, err)
	}
	body, err := s.Blobs.Scope(blob.ConversationFiles).Read(ctx, "one", files[0].Path)
	if err != nil || string(body) != "original" {
		t.Fatalf("snapshot after source deletion: %q %v", body, err)
	}
	countTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.MessageIDEQ(result.ID)))
}

func TestClaraInstructionAttachmentUsesResidentFile(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	for scope, rules := range map[blob.Scope]string{
		blob.Instructions: "conversation rules", blob.ResidentInstructions: "Clara rules",
	} {
		if err := s.Blobs.Scope(scope).Write(ctx, "one", blob.InstructionsPath, []byte(rules), 0600, false, true); err != nil {
			t.Fatal(err)
		}
	}
	submitTest(t, s, resident.ID, "send instructions", "steer")
	j := nextJob(t, s, resident.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	in := SendOutput{Channel: "web", Attachments: []SendAttachment{{Path: "local:///mnt/AGENTS.md", Type: wire.AttachmentFile}}}
	result, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "rules-call", in)
	if err != nil {
		t.Fatal(err)
	}
	row, err := replyMessage(ctx, s.DB.Client, resident.ID, result.ID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := MessageFile(row)
	if err != nil || file == nil || !blob.IsConversationFilePath(file.Path) {
		t.Fatalf("instruction attachment lost its retry identity: %s, %v", row.Attachment, err)
	}
	state.Complete, state.Final = true, "\u79c1\u4e0b\u6838\u5bf9"
	if err := s.Clara.checkReply(ctx, j, state); err != nil || !state.Complete {
		t.Fatalf("attachment-only reply was not recognized: %+v, %v", row, err)
	}
	body, err := s.Blobs.Scope(blob.ConversationFiles).Read(ctx, "one", file.Path)
	if err != nil || string(body) != "Clara rules" {
		t.Fatalf("instruction attachment body: %q, %v", body, err)
	}
	in.Attachments[0].Path = "local:///AGENTS.md"
	if retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "rules-call", in); err != nil || retry != result {
		t.Fatalf("retry through legacy path: %+v, %v", retry, err)
	}
}
