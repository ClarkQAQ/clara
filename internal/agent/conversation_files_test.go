package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/speech"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestLegacyConversationFilesMigrationAndBranch(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkLegacyConversationFilesMigrationAndBranch(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		checkLegacyConversationFilesMigrationAndBranch(t, testServiceWithDatabase(t, database, cfg))
	})
}

func checkLegacyConversationFilesMigrationAndBranch(t *testing.T, s *Service) {
	t.Helper()
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "\u65e7\u5bf9\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}
	original := "/notes.txt"
	output := "/.agents/outputs/file_old/notes.txt"
	voice := "/.agents/outputs/voice_old/\u8bed\u97f3.wav"
	unknown := "/.agents/outputs/voice_unknown/\u8bed\u97f3.wav"
	for _, name := range []string{original, output, voice, unknown} {
		if err := s.Blobs.Write(ctx, "one", name, []byte(name), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	sent, err := json.Marshal([]MessageAttachment{{Path: original, Name: "notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("original-input").SetConversationID(chat.ID).SetTurnID("").
		SetRole("user").SetBody("\u539f\u59cb\u6587\u4ef6").SetAttachments(sent).SetCreatedAt(now()).Exec(ctx); err != nil {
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
	call, err := s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("").SetKind("tool.call").
		SetBody(`{"name":"speech_generate"}`).SetCreatedAt(now()).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	result, err := json.Marshal(ToolActivity{Call: call.ID, Detail: localURI("/mnt/space" + voice)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Event.Create().SetConversationID(chat.ID).SetTurnID("").SetKind("tool.result").
		SetBody(string(result)).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := s.MigrateLegacyAgentFiles(ctx); err != nil {
			t.Fatal(err)
		}
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 20)
	if err != nil || len(files) != 4 {
		t.Fatalf("files after migration: %+v, %v", files, err)
	}
	for _, file := range files {
		body, err := s.Blobs.Scope(blob.ConversationFiles).Read(ctx, "one", file.Path)
		if err != nil || (string(body) == unknown) != strings.Contains(file.ConversationTitle, "Unknown source") {
			t.Fatalf("incorrect migrated provenance: %+v, %q, %v", file, body, err)
		}
	}
	if _, err := s.Blobs.Stat(ctx, "one", "/.agents"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy tree is still present: %v", err)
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
	if err != nil || string(body) != output {
		t.Fatalf("branch attachment disappeared: %q, %v", body, err)
	}
	entries, err := namespace.List(ctx, path.Dir(item.Path))
	if err != nil || len(entries) != 1 || entries[0].Path != item.Path {
		t.Fatalf("branch attachment directory = %+v, %v", entries, err)
	}
	if _, err := s.Blobs.Stat(ctx, "one", original); err != nil {
		t.Fatalf("library original disappeared: %v", err)
	}
	files, _, err = s.Blobs.ListConversationFiles(ctx, "one", "", "", 20)
	if err != nil || len(files) != 1 || !strings.Contains(files[0].ConversationTitle, "Unknown source") {
		t.Fatalf("unexpected items after deleting source: %+v, %v", files, err)
	}
}

func TestTemporaryConversationFilesStayPrivateOnDelete(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u804a\u5929", "")
	if err != nil {
		t.Fatal(err)
	}
	path := blob.ConversationFileRoot + "/temporary/private.txt"
	if err := s.Blobs.WriteConversationFile(ctx, "one", chat.ID, chat.Title, path, []byte("private"), nil); err != nil {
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
