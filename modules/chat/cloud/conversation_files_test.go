package conversation_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	links "clara/internal/selected/chat/cloud/attachments"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func TestBranchSharesConversationAttachments(t *testing.T) {
	agenttest.ForEachBranchDatabase(t, checkBranchSharesConversationAttachments)
}

func TestBranchAttachmentLinks(t *testing.T) {
	agenttest.ForEachBranchDatabase(t, func(t *testing.T, s *agent.Service) {
		ctx := t.Context()
		source := agenttest.OrdinaryTest(t, s)
		agenttest.SubmitTest(t, s, source.ID, "HTML_FILE_TEST", "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, source.ID)); err != nil {
			t.Fatal(err)
		}
		file := s.DB.Message.Query().Where(message.ConversationIDEQ(source.ID), message.RoleEQ("assistant")).OnlyX(ctx)
		link := links.LocalLink.FindStringSubmatch(file.Body)
		if len(link) != 2 || !strings.HasPrefix(link[1], "/files/") {
			t.Fatalf("invalid link %s", file.Body)
		}
		for range 2 {
			branch, err := s.Conversations.Branch(ctx, "one", source.ID, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Conversations.Delete(ctx, "one", source.ID, false); err != nil {
				t.Fatal(err)
			}
			rows := s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID)).Order(message.ByID()).AllX(ctx)
			if len(rows) != 2 || rows[1].Key == file.Key || rows[1].Body != file.Body {
				t.Fatal("branch lost file link")
			}
			for _, row := range rows {
				if row.DisplayGroupID == "" || row.DisplayGroupID != rows[0].DisplayGroupID || row.TurnID != "" {
					t.Fatalf("unexpected inherited group: %v", rows)
				}
			}
			got, err := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: branch.ID}}).Read(ctx, link[1])
			if err != nil || string(got) != demo.DemoTide {
				t.Fatalf("inherited HTML: %v", err)
			}
			source = branch
		}
	})
}

func checkBranchSharesConversationAttachments(t *testing.T, s *agent.Service) {
	t.Helper()
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "\u65e7\u5bf9\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}

	const contents = "source attachment"
	ref, err := s.Blobs.CreateChatOutput(ctx, "one", chat.ID, "notes.txt", []byte(contents), nil)
	output := ref.Path
	if err != nil {
		t.Fatal(err)
	}
	attached, err := json.Marshal(chatlog.Attachment{Path: output, Name: "notes.txt", Mime: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("file_old").SetConversationID(chat.ID).SetTurnID("").
		SetRole("attachment").SetBody(string(attached)).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "\u5206\u652f", "")
	if err != nil {
		t.Fatal(err)
	}
	remove := true
	if err := s.Conversations.DeleteConversation(ctx, "one", chat.ID, &remove); err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID), message.RoleEQ("attachment")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var item chatlog.Attachment
	if err := json.Unmarshal([]byte(row.Body), &item); err != nil {
		t.Fatal(err)
	}
	namespace := s.Workspace.WorkspaceNamespace(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: branch.ID}})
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
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "\u4e34\u65f6\u804a\u5929", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blobs.CreateChatOutput(ctx, "one", chat.ID, "private.txt", []byte("private"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.DeleteConversation(ctx, "one", chat.ID, nil); err != nil {
		t.Fatal(err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary attachments became visible: %+v, %v", files, err)
	}
}

func TestConversationSpeechDoesNotOutliveDeletion(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "\u6717\u8bfb", false)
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
	agenttest.EnableTestSpeech(t, s, upstream.URL)
	name, err := s.Speech.Synthesize(ctx, "one", chat.ID, "", "hello")
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := s.Blobs.ListConversationFiles(ctx, "one", "", "", 10)
	if err != nil || len(files) != 1 || files[0].Path != name || files[0].ConversationID != chat.ID {
		t.Fatalf("unexpected speech files: %+v, %v", files, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Speech.Synthesize(ctx, "one", chat.ID, "", "slow")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("speech request never reached upstream")
	}
	remove := true
	err = s.Conversations.DeleteConversation(ctx, "one", chat.ID, &remove)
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
