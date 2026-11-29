package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/wire"
	"clara-code/pkg/model"
)

func TestResidentFindsViewsAndForwardsHistoricalImage(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	origin := ordinaryTest(t, s)
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const name = "past-photo.png"
	location := blob.ConversationFileRoot + "/older/" + name
	writeInputImage(t, s, "/"+name, image.Pt(7, 9))
	body, err := s.Blobs.Read(ctx, "one", "/"+name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.WriteConversationFile(ctx, "one", origin.ID, origin.Title, location, body, func(tx *ent.Tx) error {
		row := tx.Message.Create().SetKey("historical-picture").SetConversationID(origin.ID).SetTurnID("").
			SetCreatedAt(now()).SetRole("assistant")
		_, err := createMessageBatch(ctx, tx, row, "", []MessageAttachment{{Path: location, Name: name}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Recall(ctx, "one", resident.ID, MessageSearch{Scope: "all", Query: name})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Attachment == nil || page.Messages[0].Attachment.Path != location {
		t.Fatalf("message_search historical picture = %+v, %v", page, err)
	}
	submitTest(t, s, resident.ID, "Find my old picture and send it here", "steer")
	j := nextJob(t, s, resident.ID)
	const response = "\u8fd9\u662f\u4f60\u4e4b\u524d\u53d1\u7684\u56fe\u7247\u3002"
	input := SendOutput{Channel: "web", Text: response}
	capture := &inputImageCapture{modalities: []string{"text", "image"}}
	capture.reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "search", map[string]any{"path": "/mnt/conversation", "query": name}), nil
		case 2:
			result, ok := questionTestResults(call)["search-fixture"].(model.ToolResultOutputContentText)
			var page struct{ Hits []struct{ Path string } }
			if !ok || json.Unmarshal([]byte(result.Text), &page) != nil || len(page.Hits) != 1 ||
				page.Hits[0].Path != "local://"+location {
				t.Fatalf("historical picture search = %+v", result)
			}
			input.Attachments = []SendAttachment{{Path: page.Hits[0].Path, Type: wire.AttachmentFile}}
			return knowledgeFixtureCall(t, "image_view", map[string]any{"path": page.Hits[0].Path}), nil
		case 3:
			pictures := imageParts(call.Prompt)
			if len(pictures) != 1 {
				t.Fatalf("received %d pictures, expected one historical picture", len(pictures))
			}
			picture, err := png.Decode(bytes.NewReader(pictures[0].Data))
			if err != nil || picture.Bounds().Size() != image.Pt(7, 9) {
				t.Fatalf("historical picture was not delivered: %v", err)
			}
			return knowledgeFixtureCall(t, "message_send", map[string]any{
				"channel": input.Channel, "text": input.Text, "attachments": input.Attachments,
			}), nil
		case 4:
			result, ok := questionTestResults(call)["message_send-fixture"].(model.ToolResultOutputContentText)
			var sent SentMessage
			if !ok || json.Unmarshal([]byte(result.Text), &sent) != nil || sent.Status != "delivered" {
				t.Fatalf("historical picture send = %+v", result)
			}
			if err := s.Blobs.Scope(blob.ConversationFiles).Remove(ctx, "one", location, false); err != nil {
				t.Fatal(err)
			}
			canonical, err := s.DB.Message.Query().Where(message.ConversationIDEQ(resident.ID), messageReferenceFilter(sent.ID)).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if retry, err := s.Clara.SendOutput(ctx, "one", resident.ID, j.turn, "message_send-fixture", input); err != nil || retry.ID != canonical.Key || retry.Status != sent.Status {
				t.Fatalf("retry after source was removed = %+v, %v", retry, err)
			}
			return residentTextStream(""), nil
		default:
			t.Fatalf("unexpected model request %d", step)
			return nil, nil
		}
	}
	s.Model = capture
	if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.TurnIDEQ(j.turn), message.RoleEQ("assistant")).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("mixed send = %+v, %v", rows, err)
	}
	file, err := MessageFile(rows[1])
	if err != nil || file == nil || file.Path == location || file.Name != name ||
		rows[0].Body != response || len(rows[0].Attachment) != 0 || rows[1].Body != "" ||
		rows[1].SendKey != rows[0].Key || rows[0].Key == rows[1].Key {
		t.Fatalf("expected distinct text and forwarded attachment messages: %+v, %+v, %v", rows, file, err)
	}
	snapshot, err := s.workspaceNamespace(j).Read(ctx, file.Path)
	if err != nil || !bytes.Equal(snapshot, body) {
		t.Fatalf("snapshot bytes after source removal: %v", err)
	}
	requireNoPersistedInputImages(t, s, j.turn)
}

func TestProjectAccountLibraryIsReadableAndReadOnly(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	project := testProject(t, s, "library")
	chat, err := s.CreateInProject(ctx, "one", "", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	preset, err := readProject(ctx, s.DB.Client, "one", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/library-note.txt"
	alias := agentfs.AccountLibraryRoot + path
	if err := s.Blobs.Write(ctx, "one", path, []byte("library document"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	j := job{conversation: chat.ID, account: "one", project: preset}
	namespace := s.workspaceNamespace(j)
	if body, err := namespace.Read(ctx, alias); err != nil || string(body) != "library document" {
		t.Fatalf("account library read = %q, %v", body, err)
	}
	if entry, err := namespace.Stat(ctx, alias); err != nil || entry.Mode&0222 != 0 {
		t.Fatalf("account library stat = %+v, %v", entry, err)
	}
	if err := namespace.Write(ctx, alias, []byte("overwritten"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("account library write = %v", err)
	}
	if err := namespace.Rename(ctx, alias, agentfs.SpaceRoot+"/copied.txt"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("account library move = %v", err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", LocalRoot: preset.root, WorkspaceOptions: s.workspaceOptions(j)}
	result, err := files.Tools().Search().Run(ctx, model.ToolCall{Input: `{"query":"library-note.txt"}`})
	if err != nil || result.IsError || !bytes.Contains([]byte(result.Content), []byte("local://"+alias)) {
		t.Fatalf("account library search = %+v, %v", result, err)
	}
}

func TestTemporaryAgentCanForwardPublishedAttachments(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	origin := ordinaryTest(t, s)
	destination, err := s.CreateTemporaryConversation(ctx, "one", "", "forward-from-history", nil)
	if err != nil {
		t.Fatal(err)
	}
	location := blob.ConversationFileRoot + "/past/file.txt"
	payload := []byte("original")
	if err := s.Blobs.WriteConversationFile(ctx, "one", origin.ID, origin.Title, location, payload, nil); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, destination.ID, "Forward the file", "steer")
	j := nextJob(t, s, destination.ID)
	if _, err := s.begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(map[string]string{"path": "local://" + location})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.sendFileTool(j, func() string { return agentfs.DefaultCwd }).Run(ctx, model.ToolCall{Input: string(arguments)})
	if err != nil || result.IsError {
		t.Fatalf("file_send = %+v, %v", result, err)
	}
	row, err := s.DB.Message.Query().Where(message.TurnIDEQ(j.turn), message.AttachmentNotNil()).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	file, err := MessageFile(row)
	if err != nil || file == nil || file.Path == location {
		t.Fatalf("file_send attachment = %+v, %v", file, err)
	}
	if body, err := s.workspaceNamespace(j).Read(ctx, file.Path); err != nil || !bytes.Equal(body, payload) {
		t.Fatalf("temporary snapshot = %q, %v", body, err)
	}
	originWorkspace := s.workspaceNamespace(job{account: "one", conversation: origin.ID})
	if _, err := originWorkspace.Read(ctx, file.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary snapshot exposed to source chat: %v", err)
	}
}
