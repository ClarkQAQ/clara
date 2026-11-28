package wechat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara-cloud/internal/channel/wire"
)

func TestLoginAndTextRoundTrip(t *testing.T) {
	ctx := context.Background()
	type sentMessage struct {
		ToUserID     string `json:"to_user_id"`
		ContextToken string `json:"context_token"`
		Items        []struct {
			Text struct {
				Content string `json:"text"`
			} `json:"text_item"`
			Quote map[string]string `json:"ref_msg"`
		} `json:"item_list"`
	}
	sent := make(chan sentMessage, 3)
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
			_, _ = w.Write([]byte(`{"get_updates_buf":"next","msgs":[{"message_id":"18446744073709551615","from_user_id":"peer","message_type":1,"context_token":"context","item_list":[{"type":1,"text_item":{"text":"hello"}}]}]}`))
		case pathSendMessage:
			var request struct{ Msg sentMessage }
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
		source := wire.InboundSource{Platform: "wechat", Chat: wire.ChatPrivate, SenderKind: wire.SenderUser, SenderID: "peer"}
		if value.Text != "hello" || value.ReplyKey != "context" || value.Source != source ||
			value.ID != "18446744073709551615" || value.Metadata.NativeMessageID != value.ID {
			t.Errorf("incoming %+v", value)
		}
		if err := adapter.Send(ctx, wire.SendOptions{ContextToken: value.ReplyKey}, "world"); err != nil {
			return err
		}
		return adapter.Send(ctx, wire.SendOptions{ContextToken: value.ReplyKey, QuoteMessageID: value.Metadata.NativeMessageID}, strings.Repeat("x", 4001))
	})
	if err != nil || cursor != "next" {
		t.Fatalf("poll %q %v", cursor, err)
	}
	for _, want := range []struct{ text, quote string }{
		{"world", ""}, {strings.Repeat("x", 4000), "18446744073709551615"}, {"x", ""},
	} {
		select {
		case output := <-sent:
			if output.ToUserID != "peer" || output.ContextToken != "context" || len(output.Items) != 1 {
				t.Fatalf("unexpected message for quote %q", want.quote)
			}
			item := output.Items[0]
			if item.Text.Content != want.text || item.Quote["svr_id"] != want.quote || want.quote == "" && item.Quote != nil {
				t.Fatalf("unexpected text or quote: quote = %+v, want %q", item.Quote, want.quote)
			}
		default:
			t.Fatal("missing send")
		}
	}
}

func TestTypingUsesWeChatContextAndTicket(t *testing.T) {
	actions := make(chan int, 3)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Peer    string `json:"ilink_user_id"`
			Context string `json:"context_token"`
			Ticket  string `json:"typing_ticket"`
			Status  int    `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Peer != "peer" || r.Header.Get("Authorization") != "Bearer token" {
			t.Error("typing request used the wrong peer or credential")
		}
		switch r.URL.Path {
		case pathGetConfig:
			if request.Context != "context" {
				t.Errorf("getConfig context = %q", request.Context)
			}
			_, _ = w.Write([]byte(`{"ret":0,"typing_ticket":"ticket"}`))
		case pathSendTyping:
			if request.Ticket != "ticket" {
				t.Errorf("typing ticket = %q", request.Ticket)
			}
			actions <- request.Status
			_, _ = w.Write([]byte(`{"ret":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	ctx := t.Context()
	session, err := New(fixture.URL, fixture.URL, "token", "peer").Typing(ctx, wire.TypingOptions{ContextToken: "context"})
	if err != nil {
		t.Fatal(err)
	}
	for _, active := range []bool{true, true, false} {
		if err := session.SetTyping(ctx, active); err != nil {
			t.Fatal(err)
		}
		want := typingStop
		if active {
			want = typingStart
		}
		select {
		case got := <-actions:
			if got != want {
				t.Errorf("action = %d, want %d", got, want)
			}
		default:
			t.Fatal("missing typing request")
		}
	}
}
