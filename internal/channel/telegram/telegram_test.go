package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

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
