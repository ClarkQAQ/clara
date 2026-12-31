package history_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/agent"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/testutil/sharefixture"
)

func TestResidentImageAsStickerKeepsReferenceOnReplay(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, resident.ID, "send a sticker", "steer")
	j := agenttest.NextJob(t, s, resident.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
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
	in := chatlog.SendOutput{Channel: "telegram", Attachments: []chatlog.SendAttachment{{Path: "local:///mnt/photos/fun.png", Type: wire.AttachmentSticker}}}
	result, err := s.Messages.SendOutput(ctx, "one", resident.ID, j.Turn, "sticker-call", in)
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
	var files []chatlog.MessageAttachment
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
		receipt, err := json.Marshal(messaging.DeliveryReceipt(ctx, s.DB.Client, result.ID, chatlog.SentMessage{ID: "#1", Status: state}))
		if err != nil || strings.Contains(string(receipt), `"delivered_types":["file"]`) != (state == "delivered") {
			t.Fatalf("delivery state %q: %s, %v", state, receipt, err)
		}
	}
	if err := pictures.Remove(ctx, "one", "/photos/fun.png", false); err != nil {
		t.Fatal(err)
	}
	in.Attachments[0].Path = "/mnt/photos/fun.png"
	retry, err := s.Messages.SendOutput(ctx, "one", resident.ID, j.Turn, "sticker-call", in)
	if err != nil || retry != result {
		t.Fatalf("retry after deletion: %+v %v", retry, err)
	}
	if _, err := s.Blobs.ChatFileContent(ctx, "one", files[0].Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("source deletion = %v", err)
	}
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.MessageIDEQ(result.ID)))
}

func TestSharedStickerAttachments(t *testing.T) {
	t.Run("file", func(t *testing.T) { checkSharedSticker(t, true) })
	t.Run("folder", func(t *testing.T) { checkSharedSticker(t, false) })
}

func checkSharedSticker(t *testing.T, direct bool) {
	service := agenttest.New(t)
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
	link := sharefixture.Create(t, ctx, service.Blobs, "one", sharing.ShareTarget{EntryID: root.ID}, blob.ShareViewer)
	resident, err := service.Conversations.Ensure(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Conversations.Submit(ctx, "two", resident.ID, chats.SubmitInput{Text: "Send a sticker", Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	residentJob := agenttest.NextJob(t, service, resident.ID)
	if _, err := service.Execution.Begin(ctx, residentJob); err != nil {
		t.Fatal(err)
	}
	source := agentfs.SharedRoot + "/" + root.ID + relative
	in := chatlog.SendOutput{Channel: "web", Attachments: []chatlog.SendAttachment{{Path: source, Type: wire.AttachmentSticker}}}
	send := func(call string) (chatlog.SentMessage, error) {
		return service.Messages.SendOutput(ctx, "two", resident.ID, residentJob.Turn, call, in)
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
	sharefixture.Join(t, ctx, service.Blobs, "one", "two", sharing.ShareTarget{EntryID: ordinary.ID}, blob.ShareViewer)
	other := chatlog.SendOutput{Channel: "web", Attachments: []chatlog.SendAttachment{{
		Path: agentfs.SharedRoot + "/" + ordinary.ID + "/hello.png", Type: wire.AttachmentFile,
	}}}
	if _, err := service.Messages.SendOutput(ctx, "two", resident.ID, residentJob.Turn, "ordinary-share", other); err != nil {
		t.Fatalf("ordinary shared file sent as sticker source: %v", err)
	}
	sent, err := send("sticker")
	if err != nil {
		t.Fatal(err)
	}
	row, err := chatlog.ReplyMessage(ctx, service.DB.Client, resident.ID, sent.ID)
	if err != nil {
		t.Fatal(err)
	}
	residentFile, err := chatlog.MessageFile(row)
	if err != nil || residentFile == nil || residentFile.SendType != wire.AttachmentSticker {
		t.Fatalf("resident attachment = %+v, %v", residentFile, err)
	}
	chat, err := service.Conversations.Create(ctx, "two", "Shared sticker", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Conversations.Submit(ctx, "two", chat.ID, chats.SubmitInput{Text: "Attach the sticker", Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	chatJob := agenttest.NextJob(t, service, chat.ID)
	state, err := service.Execution.Begin(ctx, chatJob)
	if err != nil {
		t.Fatal(err)
	}
	state.Final = "[sticker](local://" + source + ")"
	if err = service.Execution.Finish(ctx, chatJob, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	row = service.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.RoleEQ("assistant")).OnlyX(ctx)
	if row.Body != "[sticker]("+source+")" {
		t.Fatal(row.Body)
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
	for _, attachment := range []*chatlog.MessageAttachment{residentFile} {
		_, err := service.Blobs.ChatFileContent(ctx, "two", attachment.Path)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("published sticker %q changed after revoke: %v", attachment.Path, err)
		}
	}
}

func TestSkillPromptPath(t *testing.T) {
	service := agenttest.New(t)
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
	link := sharefixture.Create(t, ctx, service.Blobs, "one", sharing.ShareTarget{EntryID: pack.ID}, blob.ShareViewer)
	owned, err := service.Prompting.PromptSkillCatalog(ctx, "one", false)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := service.Prompting.PromptSkillCatalog(ctx, "one", true)
	if err != nil || !strings.Contains(owned.Text, `"brief" (source: local:///mnt/writing/brief/SKILL.md)`) ||
		strings.Contains(owned.Text, "lazy-loaded inline marker") || shared.Text != "" {
		t.Fatalf("owner catalog = %q, %q, %v", owned.Text, shared.Text, err)
	}
	sharefixture.Accept(t, ctx, service.Blobs, "two", link)
	owned, err = service.Prompting.PromptSkillCatalog(ctx, "two", false)
	if err != nil {
		t.Fatal(err)
	}
	shared, err = service.Prompting.PromptSkillCatalog(ctx, "two", true)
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
	s := agenttest.New(t)
	ctx := t.Context()
	resident, err := s.Conversations.Ensure(ctx, "one")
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
	agenttest.SubmitTest(t, s, resident.ID, "send instructions", "steer")
	j := agenttest.NextJob(t, s, resident.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	in := chatlog.SendOutput{Channel: "web", Attachments: []chatlog.SendAttachment{{Path: "local:///AGENTS.md", Type: wire.AttachmentFile}}}
	result, err := s.Messages.SendOutput(ctx, "one", resident.ID, j.Turn, "rules-call", in)
	if err != nil {
		t.Fatal(err)
	}
	row, err := chatlog.ReplyMessage(ctx, s.DB.Client, resident.ID, result.ID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := chatlog.MessageFile(row)
	if err != nil || file == nil || !blob.IsConversationFilePath(file.Path) {
		t.Fatalf("instruction attachment lost its retry identity: %s, %v", row.Attachment, err)
	}
	state.Complete, state.Final = true, "\u79c1\u4e0b\u6838\u5bf9"
	if err := s.Execution.CheckReply(ctx, j, state); err != nil || !state.Complete {
		t.Fatalf("attachment-only reply was not recognized: %+v, %v", row, err)
	}
	body, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, file.Path)
	if err != nil || string(body) != "Clara rules" {
		t.Fatalf("instruction attachment body: %q, %v", body, err)
	}
	in.Attachments[0].Path = "local:///AGENTS.md"
	if retry, err := s.Messages.SendOutput(ctx, "one", resident.ID, j.Turn, "rules-call", in); err != nil || retry != result {
		t.Fatalf("retry through legacy path: %+v, %v", retry, err)
	}
}
