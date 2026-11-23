package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara-cloud/internal/channel/wire"
)

func TestMediaRoundTrip(t *testing.T) {
	ctx := context.Background()
	const key = "123:fixture"
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bot" + key + "/getUpdates":
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":5,"message":{"message_id":8,"chat":{"id":17},"caption":"file","document":{"file_id":"one","file_name":"test.txt","mime_type":"text/plain"}}}]}`))
		case "/bot" + key + "/getFile":
			var input map[string]string
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["file_id"] != "one" {
				t.Errorf("getFile %v %v", input, err)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"documents/test.txt"}}`))
		case "/file/bot" + key + "/documents/test.txt":
			_, _ = w.Write([]byte("payload"))
		case "/bot" + key + "/sendDocument":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			if r.FormValue("chat_id") != "17" {
				t.Error("wrong outbound peer")
			}
			file, meta, err := r.FormFile("document")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			body, err := io.ReadAll(file)
			if err != nil || string(body) != "payload" || meta.Filename != "test.txt" {
				t.Errorf("send payload: %q %v", body, err)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	adapter := New(fixture.URL, key, "17")
	cursor, err := adapter.Receive(ctx, "", func(value wire.Inbound) error {
		if value.ID != "5" || len(value.Files) != 1 || value.ReplyKey != "8" {
			t.Fatalf("incoming %+v", value)
		}
		return adapter.SendFile(ctx, value.ReplyKey, value.Files[0])
	})
	if err != nil || cursor != "6" {
		t.Fatalf("cursor %q %v", cursor, err)
	}
}

func TestSharedReceiveIdentifiesBotAndRoutesUpdates(t *testing.T) {
	const token = "123:fixture"
	var identityRequests, updateRequests, downloads, replies atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot" + token + "/getMe":
			switch identityRequests.Add(1) {
			case 1:
				_, _ = w.Write([]byte(`{"ok":false}`))
			case 2:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"username":"other_bot"}}`))
			default:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123,"username":"clara_bot"}}`))
			}
		case "/bot" + token + "/getUpdates":
			if updateRequests.Add(1) > 1 {
				_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":[
				{"update_id":1,"message":{"message_id":101,"chat":{"id":10,"type":"private"},"text":"/pair ABCD2345"}},
				{"update_id":2,"message":{"message_id":102,"chat":{"id":-20,"type":"supergroup"},"text":"/pair@CLARA_BOT ABCD2345"}},
				{"update_id":3,"message":{"message_id":103,"chat":{"id":-20,"type":"supergroup"},"text":"/pair@other_bot ABCD2345","reply_to_message":{"from":{"id":123}}}},
				{"update_id":4,"message":{"message_id":104,"chat":{"id":-20,"type":"group"},"text":"🙂 @clara_bot hi","entities":[{"type":"mention","offset":3,"length":10}]}},
				{"update_id":5,"message":{"message_id":105,"chat":{"id":-20,"type":"group"},"text":"ABCD2345"}},
				{"update_id":6,"message":{"message_id":106,"chat":{"id":30,"type":"private"},"caption":"ABCD2345","document":{"file_id":"new","file_name":"test.txt"}}},
				{"update_id":7,"message":{"message_id":107,"chat":{"id":-20,"type":"group"},"from":{"is_bot":true},"text":"/pair@clara_bot ABCD2345"}},
				{"update_id":8,"message":{"message_id":108,"chat":{"id":-40,"type":"channel"},"text":"/pair@clara_bot ABCD2345"}},
				{"update_id":9,"message":{"message_id":109,"chat":{"id":10,"type":"private"},"text":"/pair@other_bot ABCD2345"}},
				{"update_id":10,"message":{"message_id":110,"chat":{"id":-20,"type":"supergroup"},"text":"/pair ABCD2345","reply_to_message":{"from":{"id":123}}}}
			]}`))
		case "/bot" + token + "/getFile":
			downloads.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"documents/test.txt"}}`))
		case "/file/bot" + token + "/documents/test.txt":
			_, _ = w.Write([]byte("payload"))
		case "/bot" + token + "/sendMessage":
			replies.Add(1)
			var content struct {
				ChatID string `json:"chat_id"`
				Text   string
				Reply  struct {
					ID int64 `json:"message_id"`
				} `json:"reply_parameters"`
			}
			if err := json.NewDecoder(r.Body).Decode(&content); err != nil {
				t.Error(err)
			}
			if content.ChatID != "-20" || content.Text != "paired" || content.Reply.ID != 102 {
				t.Errorf("outbound reply: %+v", content)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()

	ctx := context.Background()
	bot := New(fixture.URL, token, "")
	t.Cleanup(func() { _ = bot.Close() })
	var messages []wire.Inbound
	collect := func(message wire.Inbound) error {
		messages = append(messages, message)
		return nil
	}
	if _, err := bot.Receive(ctx, "", collect); err == nil || bot.Username() != "" || updateRequests.Load() != 0 {
		t.Fatalf("failed getMe started polling: %q, %v", bot.Username(), err)
	}
	if _, err := bot.Receive(ctx, "", collect); err == nil || bot.Username() != "" || updateRequests.Load() != 0 {
		t.Fatalf("getMe returned a different bot and started polling: %q, %v", bot.Username(), err)
	}
	cursor, err := bot.Receive(ctx, "", collect)
	if err != nil || cursor != "11" || bot.Username() != "clara_bot" {
		t.Fatalf("cursor %q, username %q, error %v", cursor, bot.Username(), err)
	}
	if len(messages) != 5 || downloads.Load() != 0 {
		t.Fatalf("got %d messages and %d eager downloads", len(messages), downloads.Load())
	}
	expected := []struct {
		peer, text               string
		group, directed, pairing bool
	}{
		{"10", "ABCD2345", false, true, true},
		{"-20", "ABCD2345", true, true, true},
		{"-20", "🙂 @clara_bot hi", true, true, false},
		{"-20", "ABCD2345", true, false, false},
		{"30", "", false, true, false},
	}
	for i, want := range expected {
		got := messages[i]
		if got.Peer != want.peer || got.PairingText != want.text || got.Group != want.group ||
			got.Directed != want.directed || got.PairingCommand != want.pairing {
			t.Errorf("message %d: got %+v, want %+v", i, got, want)
		}
	}
	if messages[4].Collect == nil || len(messages[4].Files) != 0 {
		t.Fatal("missing lazy attachment")
	}
	files, err := messages[4].Collect(ctx)
	if err != nil || len(files) != 1 || string(files[0].Body) != "payload" || downloads.Load() != 1 {
		t.Fatalf("files %+v, error %v", files, err)
	}
	if err := messages[1].Respond(ctx, "paired"); err != nil || replies.Load() != 1 {
		t.Fatalf("reply count %d, error %v", replies.Load(), err)
	}
	if _, err := bot.Receive(ctx, cursor, collect); err != nil || identityRequests.Load() != 3 {
		t.Fatalf("cached getMe count %d, error %v", identityRequests.Load(), err)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (transport fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestBotIdentityRefreshesAfterExpiration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bot := New("https://telegram.test", "123:fixture", "")
		defer bot.Close()
		var identityCalls int
		bot.client.Transport = fixtureTransport(func(req *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":[]}`
			if strings.HasSuffix(req.URL.Path, "/getMe") {
				identityCalls++
				body = `{"ok":true,"result":{"id":123,"username":"before"}}`
				if identityCalls > 1 {
					body = `{"ok":true,"result":{"id":123,"username":"after"}}`
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		poll := func() {
			t.Helper()
			if _, err := bot.Receive(t.Context(), "", nil); err != nil {
				t.Fatal(err)
			}
		}
		poll()
		time.Sleep(14 * time.Minute)
		poll()
		if name := bot.Username(); name != "before" || identityCalls != 1 {
			t.Fatalf("warm identity %q after %d calls", name, identityCalls)
		}
		time.Sleep(time.Minute)
		poll()
		if name := bot.Username(); name != "after" || identityCalls != 2 {
			t.Fatalf("refreshed identity %q after %d calls", name, identityCalls)
		}
	})
}
