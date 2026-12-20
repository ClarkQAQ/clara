package agent

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/db/ent/channelbinding"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/message"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/model"
)

func TestResidentImageAsStickerKeepsReferenceOnReplay(t *testing.T) {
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
	pictures := s.Blobs.Scope(blob.Space)
	if _, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "photos", "root"); err != nil {
		t.Fatal(err)
	}
	image, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1ZQAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	if err := pictures.Write(ctx, "one", "/photos/fun.png", image, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.ChannelBinding.Create().SetID("telegram").SetAccountID("one").
		SetPlatform(channelbinding.PlatformTelegram).SetPeer("peer").SetCredential([]byte{1}).
		SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	in := SendOutput{Channel: "telegram", Attachments: []SendAttachment{{Path: "local:///mnt/photos/fun.png", Type: wire.AttachmentSticker}}}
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
	files[0].SendType = wire.AttachmentFile
	actual, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := delivery.Update().SetFiles(actual).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"pending", "delivered"} {
		receipt, err := json.Marshal(deliveryReceipt(ctx, s.DB.Client, result.ID, SentMessage{ID: "#1", Status: state}))
		if err != nil || strings.Contains(string(receipt), `"delivered_types":["file"]`) != (state == "delivered") {
			t.Fatalf("delivery state %q: %s, %v", state, receipt, err)
		}
	}
	if err := pictures.Remove(ctx, "one", "/photos/fun.png", false); err != nil {
		t.Fatal(err)
	}
	in.Attachments[0].Path = "/mnt/photos/fun.png"
	retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "sticker-call", in)
	if err != nil || retry != result {
		t.Fatalf("retry after deletion: %+v %v", retry, err)
	}
	if _, err := s.Blobs.ChatFileContent(ctx, "one", files[0].Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("source deletion = %v", err)
	}
	countTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.MessageIDEQ(result.ID)))
}

func TestSharedStickerAttachments(t *testing.T) {
	t.Run("file", func(t *testing.T) { checkSharedSticker(t, true) })
	t.Run("folder", func(t *testing.T) { checkSharedSticker(t, false) })
}
func checkSharedSticker(t *testing.T, direct bool) {
	service := testService(t)
	ctx := t.Context()
	pictures := service.Blobs.Scope(blob.Space)
	if err := pictures.Mkdir(ctx, "one", "/photos", 0755, false); err != nil {
		t.Fatal(err)
	}
	image, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1ZQAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	if err := pictures.Write(ctx, "one", "/photos/hello.png", image, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	name := "/photos"
	relative := "/hello.png"
	if direct {
		name += relative
		relative = ""
	}
	root, err := pictures.Stat(ctx, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	link := sharefixture.Create(t, ctx, service.Blobs, "one", blob.ShareTarget{EntryID: root.ID}, blob.ShareViewer)
	resident, err := service.Clara.Ensure(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Submit(ctx, "two", resident.ID, SubmitInput{Text: "Send a sticker", Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	residentJob := nextJob(t, service, resident.ID)
	if _, err := service.begin(ctx, residentJob); err != nil {
		t.Fatal(err)
	}
	source := agentfs.SharedRoot + "/" + root.ID + relative
	in := SendOutput{Channel: "web", Attachments: []SendAttachment{{Path: source, Type: wire.AttachmentSticker}}}
	send := func(call string) (SentMessage, error) {
		return service.Clara.SendOutput(ctx, "two", resident.ID, residentJob.turn, call, in)
	}
	if _, err := send("pending"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invited sticker sent before acceptance: %v", err)
	}
	sharefixture.Accept(t, ctx, service.Blobs, "two", link)
	if err := service.Blobs.Write(ctx, "one", "/ordinary/hello.png", image, 0600, true, false); err != nil {
		t.Fatal(err)
	}
	ordinary, err := service.Blobs.Stat(ctx, "one", "/ordinary")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, service.Blobs, "one", "two", blob.ShareTarget{EntryID: ordinary.ID}, blob.ShareViewer)
	other := SendOutput{Channel: "web", Attachments: []SendAttachment{{
		Path: agentfs.SharedRoot + "/" + ordinary.ID + "/hello.png", Type: wire.AttachmentFile,
	}}}
	if _, err := service.Clara.SendOutput(ctx, "two", resident.ID, residentJob.turn, "ordinary-share", other); err != nil {
		t.Fatalf("ordinary shared file sent as sticker source: %v", err)
	}
	sent, err := send("sticker")
	if err != nil {
		t.Fatal(err)
	}
	row, err := replyMessage(ctx, service.DB.Client, resident.ID, sent.ID)
	if err != nil {
		t.Fatal(err)
	}
	residentFile, err := MessageFile(row)
	if err != nil || residentFile == nil || residentFile.SendType != wire.AttachmentSticker {
		t.Fatalf("resident attachment = %+v, %v", residentFile, err)
	}
	chat, err := service.Create(ctx, "two", "Shared sticker", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Submit(ctx, "two", chat.ID, SubmitInput{Text: "Attach the sticker", Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	chatJob := nextJob(t, service, chat.ID)
	if _, err := service.begin(ctx, chatJob); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"path": source, "type": "sticker"})
	if err != nil {
		t.Fatal(err)
	}
	fileSend := service.sendFileTool(chatJob, func() string { return agentfs.DefaultCwd })
	result, err := fileSend.Run(ctx, model.ToolCall{Input: string(args)})
	if err != nil || result.IsError {
		t.Fatalf("file_send = %+v, %v", result, err)
	}
	row, err = service.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("assistant")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chatFile, err := MessageFile(row)
	if err != nil || chatFile == nil || chatFile.SendType != wire.AttachmentSticker || chatFile.MIME != "image/png" || chatFile.Name != "hello.png" {
		t.Fatalf("ordinary attachment = %+v, %v", chatFile, err)
	}
	if err := service.Blobs.RemoveMember(ctx, "one", root.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if err := pictures.Remove(ctx, "one", "/photos", true); err != nil {
		t.Fatal(err)
	}
	if retry, err := send("sticker"); err != nil || retry != sent {
		t.Fatalf("retry of published sticker = %+v, %v", retry, err)
	}
	if _, err := send("revoked"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("sticker remained sendable after revoke: %v", err)
	}
	if _, err := fileSend.Run(ctx, model.ToolCall{Input: string(args)}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("sticker remained attachable after revoke: %v", err)
	}
	for _, attachment := range []*MessageAttachment{residentFile, chatFile} {
		_, err := service.Blobs.ChatFileContent(ctx, "two", attachment.Path)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("published sticker %q changed after revoke: %v", attachment.Path, err)
		}
	}
}

func TestSkillPromptPath(t *testing.T) {
	service := testService(t)
	ctx := t.Context()
	skills := service.Blobs.Scope(blob.Space)
	if err := skills.Mkdir(ctx, "one", "/writing", 0755, false); err != nil {
		t.Fatal(err)
	}
	folder, err := skills.Stat(ctx, "one", "/writing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Blobs.CreateSkill(ctx, "one", folder.ID, "brief", []byte("---\ntype: skill\n---\nlazy-loaded inline marker")); err != nil {
		t.Fatal(err)
	}
	pack, err := skills.Stat(ctx, "one", "/writing")
	if err != nil {
		t.Fatal(err)
	}
	link := sharefixture.Create(t, ctx, service.Blobs, "one", blob.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	owned, err := service.promptSkillCatalog(ctx, "one", false)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := service.promptSkillCatalog(ctx, "one", true)
	if err != nil || !strings.Contains(owned.Text, `"brief" (source: local:///mnt/writing/brief/SKILL.md)`) ||
		strings.Contains(owned.Text, "lazy-loaded inline marker") || shared.Text != "" {
		t.Fatalf("owner catalog = %q, %q, %v", owned.Text, shared.Text, err)
	}
	sharefixture.Accept(t, ctx, service.Blobs, "two", link)
	owned, err = service.promptSkillCatalog(ctx, "two", false)
	if err != nil {
		t.Fatal(err)
	}
	shared, err = service.promptSkillCatalog(ctx, "two", true)
	expected := "local:///shared/" + pack.ID + "/brief/SKILL.md"
	if err != nil || owned.Text != "" || !strings.Contains(shared.Text, expected) || strings.Contains(shared.Text, "lazy-loaded inline marker") {
		t.Fatalf("recipient catalog = %q, %q, %v", owned.Text, shared.Text, err)
	}
	skill, err := skills.Stat(ctx, "one", "/writing/brief")
	if err != nil {
		t.Fatal(err)
	}
	alias := blob.LibraryFileRoot + "/" + skill.ID + "/brief"
	if err := skills.Write(ctx, "one", "/writing/brief/SKILL.md", []byte("---\ntype: skill\n---\nupdated manifest"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	content, err := service.Blobs.ChatFileContent(ctx, "two", alias)
	if err != nil {
		t.Fatal(err)
	}
	body, err := service.Blobs.ReadDownload(ctx, content)
	if err != nil || !strings.Contains(string(body), "updated manifest") {
		t.Fatalf("shared skill content: %q, %v", body, err)
	}
	if err := service.Blobs.RemoveMember(ctx, "one", pack.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Blobs.ChatFileContent(ctx, "two", alias); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked shared skill still readable: %v", err)
	}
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
	in := SendOutput{Channel: "web", Attachments: []SendAttachment{{Path: "local:///AGENTS.md", Type: wire.AttachmentFile}}}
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
	body, err := s.workspaceNamespace(j).Read(ctx, file.Path)
	if err != nil || string(body) != "Clara rules" {
		t.Fatalf("instruction attachment body: %q, %v", body, err)
	}
	in.Attachments[0].Path = "local:///AGENTS.md"
	if retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "rules-call", in); err != nil || retry != result {
		t.Fatalf("retry through legacy path: %+v, %v", retry, err)
	}
}
