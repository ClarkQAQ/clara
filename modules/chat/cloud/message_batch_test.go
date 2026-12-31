package conversation_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	speechtools "clara/internal/selected/media/agent/speech"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
)

func TestSubmittedFilesAreIndependentMessagesAndOneModelInput(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	paths := []string{"/first.txt", "/second.txt"}
	for index := len(paths); index < 101; index++ {
		paths = append(paths, fmt.Sprintf("/file-%03d.txt", index))
	}
	for _, path := range paths {
		if err := s.Blobs.Write(ctx, "one", path, []byte(path), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	in := chats.SubmitInput{Text: "\u8bf7\u67e5\u770b\u8fd9\u4e9b\u6587\u4ef6", Paths: paths, Mode: "steer", RequestID: "message-batch"}
	first, err := s.Conversations.Submit(ctx, "one", chat.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := s.Conversations.Submit(ctx, "one", chat.ID, in); err != nil || retry != first {
		t.Fatalf("resubmission = %+v, %v, want %+v", retry, err, first)
	}
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != len(paths)+1 {
		t.Fatalf("persisted messages = %+v, %v", rows, err)
	}
	if rows[0].Key != first.MessageID || rows[0].Body != in.Text || len(rows[0].Attachment) != 0 {
		t.Fatalf("unexpected text message: %+v", rows[0])
	}
	var uploaded []string
	for index, row := range rows[1:] {
		file, err := chatlog.MessageFile(row)
		if err != nil || file == nil || file.SourcePath != paths[index] || !blob.IsConversationFilePath(file.Path) || row.Body != "" ||
			row.Role != "user" || row.SendKey != first.MessageID || row.Key != chatlog.MessageAttachmentKey(first.MessageID, index) {
			t.Fatalf("unexpected file message: %+v, %+v, %v", row, file, err)
		}
		uploaded = append(uploaded, file.Path)
	}
	turn := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := s.Execution.Receive(ctx, turn, state)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("first model inputs = %+v, %v", inputs, err)
	}
	part, ok := model.AsMessagePart[model.TextPart](inputs[0].Content[0])
	modelInput := strings.Split(part.Text, "\nAttachment: ")
	if !ok || !strings.Contains(modelInput[0], in.Text) || len(modelInput) != len(uploaded)+1 {
		t.Fatalf("model received %q", part.Text)
	}
	for index, name := range uploaded {
		if modelInput[index+1] != "local://"+name {
			t.Fatalf("model attachment %d = %q, want path %q", index, modelInput[index+1], name)
		}
	}
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "\u8fd9\u4e00\u4efd", ReplyTo: rows[2].Key, Mode: "steer", RequestID: "quote-file"}); err != nil {
		t.Fatal(err)
	}
	inputs, err = s.Execution.Receive(ctx, turn, state)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("reply model inputs = %+v, %v", inputs, err)
	}
	part, ok = model.AsMessagePart[model.TextPart](inputs[0].Content[0])
	if !ok || !strings.Contains(part.Text, "Replying to the following message:\nsecond.txt\n\n\u8fd9\u4e00\u4efd") {
		t.Fatalf("model received quote %q", part.Text)
	}
	hits, _, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: "second.txt"})
	if err != nil || len(hits) != 1 || hits[0].ID != rows[2].Key || hits[0].Attachment == nil || hits[0].Attachment.Name != "second.txt" {
		t.Fatalf("file search = %+v, %v", hits, err)
	}
	state.Final = "\u68c0\u67e5\u5b8c\u6210"
	if _, err := s.Execution.Complete(ctx, turn, state); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "\u9644\u4ef6\u5206\u652f", chatlog.AnswerMessageKey(turn.Turn))
	if err != nil {
		t.Fatal(err)
	}
	cloned, err := s.DB.Message.Query().Where(message.KeyEQ(chatlog.BranchMessageKey(branch.ID, rows[2].Key))).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	file, err := chatlog.MessageFile(cloned)
	if err != nil || file == nil || file.Path != uploaded[1] || cloned.SendKey != chatlog.BranchMessageKey(branch.ID, first.MessageID) {
		t.Fatalf("branched file message = %+v, %v", cloned, err)
	}
	data, err := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: branch.ID}}).Read(ctx, file.Path)
	if err != nil || string(data) != paths[1] {
		t.Fatalf("branched file data = %q, %v", data, err)
	}
}

func TestMessageSpeechTextExcludesAttachmentMessagesAndLinks(t *testing.T) {
	for _, test := range []struct {
		name string
		row  ent.Message
		want string
	}{
		{"assistant text", ent.Message{Role: "assistant", Body: "\u8bf7\u67e5\u770b [\u8bed\u97f3.wav](attachment:file_1)\n\n\u8bf4\u660e"}, "\u8bf7\u67e5\u770b \n\n\u8bf4\u660e"},
		{"links only", ent.Message{Role: "assistant", Body: "[\u7ed3\u679c\u8868](attachment:file_1)"}, ""},
		{"file", ent.Message{Role: "assistant", Body: "\u65e7\u540d\u79f0", Attachment: json.RawMessage("{\"name\":\"\u65e7\u540d\u79f0\"}")}, ""},
		{"user", ent.Message{Role: "user", Body: "\u4f60\u597d"}, ""},
		{"oversize UTF-8", ent.Message{Role: "assistant", Body: strings.Repeat("\u4f60", 6000)}, strings.Repeat("\u4f60", 6000)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if actual := speechtools.MessageSpeechText(&test.row); actual != test.want {
				t.Fatalf("speech = %q, want %q", actual, test.want)
			}
		})
	}
}
