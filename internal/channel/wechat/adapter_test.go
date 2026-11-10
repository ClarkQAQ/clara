package wechat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara-cloud/internal/channel/wire"
)

func TestLoginAndTextRoundTrip(t *testing.T) {
	ctx := context.Background()
	sent := make(chan outgoingMessage, 1)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case pathQRCode:
			_, _ = w.Write([]byte(`{"qrcode":"fixture","qrcode_img_content":"https://example.test/qr"}`))
		case pathQRStatus:
			if r.URL.Query().Get("qrcode") != "fixture" {
				t.Error("missing QR key")
			}
			_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"token","ilink_user_id":"peer"}`))
		case pathGetUpdates:
			if r.Header.Get("Authorization") != "Bearer token" {
				t.Error("missing iLink authorization")
			}
			_, _ = w.Write([]byte(`{"get_updates_buf":"next","msgs":[{"message_id":1,"from_user_id":"peer","message_type":1,"context_token":"context","item_list":[{"type":1,"text_item":{"text":"hello"}}]}]}`))
		case pathSendMessage:
			var request struct{ Msg outgoingMessage }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			sent <- request.Msg
			_, _ = w.Write([]byte(`{"ret":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	code, link, err := QR(ctx, fixture.URL)
	if err != nil || code != "fixture" || link == "" {
		t.Fatalf("QR %q %q %v", code, link, err)
	}
	login, err := QRStatus(ctx, fixture.URL, code, "")
	if err != nil || login.Status != "confirmed" {
		t.Fatalf("login %+v %v", login, err)
	}
	adapter := New(fixture.URL, fixture.URL, login.Token, login.Peer)
	cursor, err := adapter.Receive(ctx, "", func(value wire.Inbound) error {
		if value.Text != "hello" || value.ReplyKey != "context" {
			t.Errorf("incoming %+v", value)
		}
		return adapter.Send(ctx, value.ReplyKey, "world")
	})
	if err != nil || cursor != "next" {
		t.Fatalf("poll %q %v", cursor, err)
	}
	select {
	case output := <-sent:
		if output.ToUserID != "peer" || output.ContextToken != "context" || output.ItemList[0].TextItem.Text != "world" {
			t.Fatalf("reply %+v", output)
		}
	default:
		t.Fatal("missing send")
	}
}
