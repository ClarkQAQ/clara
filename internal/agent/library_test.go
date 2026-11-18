package agent

import (
	"encoding/json"
	"testing"

	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/internal/blob"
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
	in := SendOutput{Channel: "telegram", Attachments: []string{"local:///mnt/stickers/fun.png"}}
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
	in.Attachments[0] = "local:///.agents/stickers/fun.png"
	retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "sticker-call", in)
	if err != nil || retry != result {
		t.Fatalf("retry after deletion: %+v %v", retry, err)
	}
	body, err := s.Blobs.Read(ctx, "one", files[0].Path)
	if err != nil || string(body) != "original" {
		t.Fatalf("snapshot after source deletion: %q %v", body, err)
	}
	countTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.MessageIDEQ(result.ID)))
}
