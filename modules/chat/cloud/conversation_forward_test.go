package conversation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/chat/cloud/activity"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

func TestResidentFindsViewsAndForwardsHistoricalImage(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	origin := agenttest.OrdinaryTest(t, s)
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const name = "past-photo.png"
	var location string
	agenttest.WriteInputImage(t, s, "/fixture.png", image.Pt(7, 9))
	body, err := s.Blobs.Read(ctx, "one", "/fixture.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.CreateChatOutput(ctx, "one", origin.ID, name, body, func(tx *ent.Tx, ref blob.ChatFile) error {
		location = ref.Path
		row := tx.Message.Create().SetKey("historical-picture").SetConversationID(origin.ID).SetTurnID("").
			SetCreatedAt(host.Now()).SetRole("assistant")
		_, err := chatlog.CreateMessageBatch(ctx, tx, row, "", []chatlog.MessageAttachment{{Path: location, Name: name}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := s.Search.Recall(ctx, "one", resident.ID, chatsearch.MessageSearch{Scope: "all", Query: name})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Attachment == nil || page.Messages[0].Attachment.Path != location {
		t.Fatalf("clara__context__list historical picture = %+v, %v", page, err)
	}
	agenttest.SubmitTest(t, s, resident.ID, "Find my old picture and send it here", "steer")
	j := agenttest.NextJob(t, s, resident.ID)
	const response = "\u8fd9\u662f\u4f60\u4e4b\u524d\u53d1\u7684\u56fe\u7247\u3002"
	input := chatlog.SendOutput{Channel: "web", Text: response}
	capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
	capture.Reply = func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.KnowledgeFixtureCall(t, "clara__library__list", map[string]any{"path": blob.LibraryFileRoot, "query": name}), nil
		case 2:
			result, ok := agenttest.QuestionTestResults(call)["clara__library__list-fixture"].(model.ToolResultOutputContentText)
			var page struct{ Hits []struct{ Path string } }
			if !ok || json.Unmarshal([]byte(result.Text), &page) != nil || len(page.Hits) != 1 ||
				page.Hits[0].Path != "local://"+location {
				t.Fatalf("historical picture search = %+v", result)
			}
			input.Attachments = []chatlog.SendAttachment{{Path: page.Hits[0].Path, Type: wire.AttachmentFile}}
			return agenttest.KnowledgeFixtureCall(t, "view", map[string]any{"path": page.Hits[0].Path}), nil
		case 3:
			pictures := agenttest.ImageParts(call.Prompt)
			if len(pictures) != 1 {
				t.Fatalf("received %d pictures, expected one historical picture", len(pictures))
			}
			picture, err := png.Decode(bytes.NewReader(pictures[0].Data))
			if err != nil || picture.Bounds().Size() != image.Pt(7, 9) {
				t.Fatalf("historical picture was not delivered: %v", err)
			}
			return agenttest.KnowledgeFixtureCall(t, "clara__message__send", map[string]any{
				"channel": input.Channel, "text": input.Text, "attachments": input.Attachments,
			}), nil
		case 4:
			result, ok := agenttest.QuestionTestResults(call)["clara__message__send-fixture"].(model.ToolResultOutputContentText)
			var sent chatlog.SentMessage
			if !ok || json.Unmarshal([]byte(result.Text), &sent) != nil || sent.Status != "delivered" {
				t.Fatalf("historical picture send = %+v", result)
			}
			if err := s.Blobs.Rename(ctx, "one", blob.DefaultChatFolder+"/past-photo.png", "/renamed.png"); err != nil {
				t.Fatal(err)
			}
			canonical, err := s.DB.Message.Query().Where(message.ConversationIDEQ(resident.ID), chatlog.MessageReferenceFilter(sent.ID)).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			row, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.call")).Order(ent.Desc(event.FieldID)).First(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var activity activity.ToolActivity
			if err := json.Unmarshal([]byte(row.Body), &activity); err != nil || activity.Name != "clara__message__send" || activity.ScriptID == "" {
				t.Fatalf("missing delivery identity: %v", err)
			}
			key := activity.ScriptID + "/" + activity.CallID
			if retry, err := s.Messages.SendOutput(ctx, "one", resident.ID, j.Turn, key, input); err != nil || retry.ID != canonical.Key || retry.Status != sent.Status {
				t.Fatalf("retry after source was removed = %+v, %v", retry, err)
			}
			return agenttest.ResidentTextStream(""), nil
		default:
			t.Fatalf("unexpected model request %d", step)
			return nil, nil
		}
	}
	s.Model = capture
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant")).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("mixed send = %+v, %v", rows, err)
	}
	file, err := chatlog.MessageFile(rows[1])
	if err != nil || file == nil || file.Path != location || file.Name != name ||
		rows[0].Body != response || len(rows[0].Attachment) != 0 || rows[1].Body != "" ||
		rows[1].SendKey != rows[0].Key || rows[0].Key == rows[1].Key {
		t.Fatalf("expected distinct text and forwarded attachment messages: %+v, %+v, %v", rows, file, err)
	}
	snapshot, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, file.Path)
	if err != nil || !bytes.Equal(snapshot, body) {
		t.Fatalf("snapshot bytes after source removal: %v", err)
	}
	agenttest.RequireNoPersistedInputImages(t, s, j.Turn)
}

func TestProjectAccountLibraryIsReadableAndReadOnly(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	project := agenttest.TestProject(t, s, "library")
	chat, err := s.Conversations.CreateInProject(ctx, "one", "", false, project.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	preset, err := turnstate.ReadProject(ctx, s.DB.Client, "one", project.ID)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/library-note.txt"
	alias := agentfs.MountRoot + path
	if err := s.Blobs.Write(ctx, "one", path, []byte("library document"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	j := turnstate.Job{
		Identity:  turnstate.Identity{Conversation: chat.ID, Account: "one"},
		Resources: turnstate.Resources{Project: preset},
	}
	namespace := s.Workspace.WorkspaceNamespace(j)
	if body, err := namespace.Read(ctx, alias); err != nil || string(body) != "library document" {
		t.Fatalf("account library read = %q, %v", body, err)
	}
	if entry, err := namespace.Stat(ctx, alias); err != nil || entry.Mode&0222 != 0 {
		t.Fatalf("account library stat = %+v, %v", entry, err)
	}
	if err := namespace.Write(ctx, alias, []byte("overwritten"), 0600, false, true); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("account library write = %v", err)
	}
	if err := namespace.Rename(ctx, alias, agentfs.MountRoot+"/copied.txt"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("account library move = %v", err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", LocalRoot: preset.Root, WorkspaceOptions: s.Workspace.WorkspaceOptions(j)}
	result, err := files.Tools().Search().Run(ctx, model.ToolCall{Input: `{"query":"library-note.txt"}`})
	if err != nil || result.IsError || !bytes.Contains([]byte(result.Content), []byte("local://"+alias)) {
		t.Fatalf("account library search = %+v, %v", result, err)
	}
}

func TestTemporaryAgentCanForwardPublishedAttachments(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	origin := agenttest.OrdinaryTest(t, s)
	destination, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "forward-from-history", nil)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("original")
	ref, err := s.Blobs.CreateChatOutput(ctx, "one", origin.ID, "file.txt", payload, nil)
	location := ref.Path
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, destination.ID, "Forward the file", "steer")
	j := agenttest.NextJob(t, s, destination.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	state.Final = "[forward](local://" + location + ")"
	if err = s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if state.Final != "[forward]("+location+")" {
		t.Fatal(state.Final)
	}
	file := ref
	if body, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, file.Path); err != nil || !bytes.Equal(body, payload) {
		t.Fatalf("temporary snapshot = %q, %v", body, err)
	}
	originWorkspace := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: origin.ID}})
	if body, err := originWorkspace.Read(ctx, file.Path); err != nil || !bytes.Equal(body, payload) {
		t.Fatalf("shared original unavailable to source chat: %v", err)
	}
}
