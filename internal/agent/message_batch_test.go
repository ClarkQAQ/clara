package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/model"
)

func TestSubmittedFilesAreIndependentMessagesAndOneModelInput(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	paths := []string{"/first.txt", "/second.txt"}
	for _, path := range paths {
		if err := s.Blobs.Write(ctx, "one", path, []byte(path), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	in := SubmitInput{Text: "请查看这些文件", Paths: paths, Mode: "steer", RequestID: "message-batch"}
	first, err := s.Submit(ctx, "one", chat.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := s.Submit(ctx, "one", chat.ID, in); err != nil || retry != first {
		t.Fatalf("resubmission = %+v, %v, want %+v", retry, err, first)
	}
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)).Order(message.ByID()).All(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("persisted messages = %+v, %v", rows, err)
	}
	if rows[0].Key != first.MessageID || rows[0].Body != in.Text || len(rows[0].Attachment) != 0 {
		t.Fatalf("unexpected text message: %+v", rows[0])
	}
	var uploaded []string
	for index, row := range rows[1:] {
		file, err := MessageFile(row)
		if err != nil || file == nil || file.SourcePath != paths[index] || !blob.IsConversationFilePath(file.Path) || row.Body != "" ||
			row.Role != "user" || row.SendKey != first.MessageID || row.Key != entstore.MessageAttachmentKey(first.MessageID, index) {
			t.Fatalf("unexpected file message: %+v, %+v, %v", row, file, err)
		}
		uploaded = append(uploaded, file.Path)
	}
	turn := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := s.receive(ctx, turn, state)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("first model inputs = %+v, %v", inputs, err)
	}
	part, ok := model.AsMessagePart[model.TextPart](inputs[0].Content[0])
	if !ok || !strings.Contains(part.Text, in.Text) || !strings.Contains(part.Text, uploaded[0]) || !strings.Contains(part.Text, uploaded[1]) ||
		strings.Count(part.Text, "\nAttachment: ") != 2 {
		t.Fatalf("model received %q", part.Text)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "这一份", ReplyTo: rows[2].Key, Mode: "steer", RequestID: "quote-file"}); err != nil {
		t.Fatal(err)
	}
	inputs, err = s.receive(ctx, turn, state)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("reply model inputs = %+v, %v", inputs, err)
	}
	part, ok = model.AsMessagePart[model.TextPart](inputs[0].Content[0])
	if !ok || !strings.Contains(part.Text, "Replying to the following message:\nsecond.txt\n\n这一份") {
		t.Fatalf("model received quote %q", part.Text)
	}
	hits, err := s.Search(ctx, "one", "second.txt")
	if err != nil || len(hits) != 1 || hits[0].ID != rows[2].Key || hits[0].Attachment == nil || hits[0].Attachment.Name != "second.txt" {
		t.Fatalf("file search = %+v, %v", hits, err)
	}
	state.Final = "检查完成"
	if _, err := s.complete(ctx, turn, state); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "附件分支", turn.turn+":answer")
	if err != nil {
		t.Fatal(err)
	}
	cloned, err := s.DB.Message.Query().Where(message.KeyEQ(branch.ID + ":" + rows[2].Key)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	file, err := MessageFile(cloned)
	if err != nil || file == nil || file.Path == uploaded[1] || cloned.SendKey != branch.ID+":"+first.MessageID {
		t.Fatalf("branched file message = %+v, %v", cloned, err)
	}
	data, err := s.Blobs.Scope(blob.ConversationFiles).Read(ctx, "one", file.Path)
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
		{"assistant text", ent.Message{Role: "assistant", Body: "请查看 [语音.wav](attachment:file_1)\n\n说明"}, "请查看 \n\n说明"},
		{"links only", ent.Message{Role: "assistant", Body: "[结果表](attachment:file_1)"}, ""},
		{"file", ent.Message{Role: "assistant", Body: "旧名称", Attachment: json.RawMessage(`{"name":"旧名称"}`)}, ""},
		{"user", ent.Message{Role: "user", Body: "你好"}, ""},
		{"oversize UTF-8", ent.Message{Role: "assistant", Body: strings.Repeat("你", maxSpeechTextBytes/3+1)}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if actual := MessageSpeechText(&test.row); actual != test.want {
				t.Fatalf("speech = %q, want %q", actual, test.want)
			}
		})
	}
}
