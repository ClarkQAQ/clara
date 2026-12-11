package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"clara/internal/speech"
	"clara/internal/testutil/postgresfixture"
)

func TestBranchSharesConversationAttachments(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkBranchSharesConversationAttachments(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		checkBranchSharesConversationAttachments(t, testServiceWithDatabase(t, database, cfg))
	})
}

func checkBranchSharesConversationAttachments(t *testing.T, s *Service) {
	t.Helper()
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "\u65e7\u5bf9\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}

	const contents = "source attachment"
	ref, err := s.Blobs.CreateChatOutput(ctx, "one", chat.ID, "notes.txt", []byte(contents), nil)
	output := ref.Path
	if err != nil {
		t.Fatal(err)
	}
	attached, err := json.Marshal(attachment{Path: output, Name: "notes.txt", Mime: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("file_old").SetConversationID(chat.ID).SetTurnID("").
		SetRole("attachment").SetBody(string(attached)).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "\u5206\u652f", "")
	if err != nil {
		t.Fatal(err)
	}
	remove := true
	if err := s.DeleteConversation(ctx, "one", chat.ID, &remove); err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID), message.RoleEQ("attachment")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var item attachment
	if err := json.Unmarshal([]byte(row.Body), &item); err != nil {
		t.Fatal(err)
	}
	namespace := s.workspaceNamespace(job{account: "one", conversation: branch.ID})
	body, err := namespace.Read(ctx, item.Path)
	if err != nil || item.Path != output || string(body) != contents {
		t.Fatalf("branch attachment disappeared: %q, %v", body, err)
	}
	entries, err := namespace.List(ctx, path.Dir(item.Path))
	if err != nil || len(entries) != 1 || entries[0].Path != item.Path {
		t.Fatalf("branch attachment directory = %+v, %v", entries, err)
	}
}

func TestTemporaryConversationFilesStayPrivateOnDelete(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u804a\u5929", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.CreateChatOutput(ctx, "one", chat.ID, "private.txt", []byte("private"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteConversation(ctx, "one", chat.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary attachments became visible: %+v, %v", files, err)
	}
}

func TestConversationSpeechDoesNotOutliveDeletion(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "\u6717\u8bfb", false)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		if r.FormValue("text") == "slow" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write([]byte{1, 0, 2, 0})
	}))
	t.Cleanup(upstream.Close)
	s.Speech = speech.New(config.Env{SpeechHTTPURL: upstream.URL, SpeechVoices: []string{"test:voice"}, SpeechRequestTimeout: 2 * time.Second})
	name, err := s.Synthesize(ctx, "one", chat.ID, "", "hello")
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 1 || files[0].Path != name || files[0].ConversationID != chat.ID {
		t.Fatalf("unexpected speech files: %+v, %v", files, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Synthesize(ctx, "one", chat.ID, "", "slow")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("speech request never reached upstream")
	}
	remove := true
	err = s.DeleteConversation(ctx, "one", chat.ID, &remove)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !ent.IsNotFound(err) {
		t.Fatalf("speech was accepted after deleting its conversation: %v", err)
	}
	files, _, err = s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("orphaned speech file: %+v, %v", files, err)
	}
}

func submittedFilePath(t *testing.T, s *Service, key string, index int) string {
	t.Helper()
	row, err := s.DB.Submission.Query().Where(submission.KeyEQ(key)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var files []MessageAttachment
	if err = json.Unmarshal(row.Attachments, &files); err != nil || index >= len(files) {
		t.Fatalf("attachments = %s, %v", row.Attachments, err)
	}
	return files[index].Path
}
