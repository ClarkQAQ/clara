package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/transferidle"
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
	code, link, err := QR(ctx, fixture.URL, runtimesettings.DefaultLimits)
	if err != nil || code != "fixture" || link == "" {
		t.Fatalf("QR %q %q %v", code, link, err)
	}
	login, err := QRStatus(ctx, fixture.URL, code, "", runtimesettings.DefaultLimits)
	if err != nil || login.Status != "confirmed" {
		t.Fatalf("login %+v %v", login, err)
	}
	adapter := New(fixture.URL, fixture.URL, login.Token, login.Peer, runtimesettings.DefaultLimits)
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
	session, err := New(fixture.URL, fixture.URL, "token", "peer", runtimesettings.DefaultLimits).Typing(ctx, wire.TypingOptions{ContextToken: "context"})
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

func TestExplicitImageAndFileDelivery(t *testing.T) {
	var bitmap bytes.Buffer
	if err := png.Encode(&bitmap, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	types := make(chan int, 3)
	items := make(chan outgoingItem, 3)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case pathGetUploadURL:
			var request struct {
				MediaType int `json:"media_type"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			types <- request.MediaType
			_, _ = w.Write([]byte(`{"upload_param":"fixture"}`))
		case "/upload":
			if count, err := io.Copy(io.Discard, r.Body); err != nil || count == 0 {
				t.Errorf("empty encrypted upload: %v", err)
			}
		case pathSendMessage:
			var request struct{ Msg outgoingMessage }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Msg.ItemList) != 1 || request.Msg.ContextToken != "context" {
				t.Errorf("invalid outgoing request: %+v, %v", request.Msg, err)
				return
			}
			item := request.Msg.ItemList[0]
			if item.FileItem != nil && item.FileItem.FileName == "unsupported.png" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			items <- item
			_, _ = w.Write([]byte(`{"ret":0}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	adapter := New(fixture.URL, fixture.URL, "token", "peer", runtimesettings.DefaultLimits)
	f := wire.File{Name: "photo.png", Body: bitmap.Bytes(), Mime: "image/png"}
	options := wire.SendOptions{ContextToken: "context"}
	for _, send := range []struct {
		typeID wire.AttachmentType
		image  bool
	}{{wire.AttachmentFile, false}, {wire.AttachmentImage, true}, {wire.AttachmentSticker, true}, {"", true}} {
		f.Type = send.typeID
		if err := adapter.SendFile(t.Context(), options, f); err != nil {
			t.Fatal(err)
		}
		select {
		case media := <-types:
			if send.image && media != mediaImage || !send.image && media != mediaFile {
				t.Errorf("%q uploaded as media type %d", send.typeID, media)
			}
		default:
			t.Fatal("missing upload")
		}
		select {
		case item := <-items:
			if send.image && (item.Type != itemImage || item.ImageItem == nil || item.FileItem != nil) ||
				!send.image && (item.Type != itemFile || item.FileItem == nil || item.FileItem.FileName != f.Name || item.ImageItem != nil) {
				t.Errorf("%q produced %+v", send.typeID, item)
			}
		default:
			t.Fatal("missing sent item")
		}
	}
	invalid := wire.File{Name: "photo.png", Body: []byte("not an image"), Mime: "image/png", Type: wire.AttachmentImage}
	if err := adapter.SendFile(t.Context(), options, invalid); !errors.Is(err, wire.ErrAttachmentUnavailable) || len(types) != 0 {
		t.Fatalf("invalid image started an upload: %v", err)
	}
	f.Name, f.Type = "unsupported.png", wire.AttachmentFile
	if err := adapter.SendFile(t.Context(), options, f); !errors.Is(err, wire.ErrAttachmentUnavailable) {
		t.Fatalf("definitive upload rejection = %v", err)
	}
}

func TestReceiveFifthAttachmentRetryIsAtomic(t *testing.T) {
	key := []byte("0123456789abcdef")
	msg := wireMessage{MessageID: "42", MessageType: messageFromUser, FromUserID: "peer", ContextToken: "context"}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		media := &cdnMedia{EncryptQueryParam: name, AESKey: encodeAESKeyBase64(key)}
		msg.ItemList = append(msg.ItemList, messageItem{Type: itemFile, FileItem: &fileItem{FileName: name, Media: media}})
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pathGetUpdates {
			_ = json.NewEncoder(w).Encode(getUpdatesResponse{Msgs: []json.RawMessage{raw}, GetUpdatesBuf: "next"})
			return
		}
		name := r.URL.Query().Get("encrypted_query_param")
		if name == "e" {
			attempts++
			if attempts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		data, err := encryptECB([]byte(name), key)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write(data)
	}))
	defer f.Close()
	adapter := New(f.URL, f.URL, "token", "peer", runtimesettings.DefaultLimits)
	var received []wire.Inbound
	emit := func(in wire.Inbound) error { received = append(received, in); return nil }
	cursor, err := adapter.Receive(t.Context(), "start", emit)
	if err == nil || cursor != "start" || len(received) != 0 {
		t.Fatalf("partial delivery: %q, %v, %v", cursor, err, received)
	}
	cursor, err = adapter.Receive(t.Context(), cursor, emit)
	if err != nil || cursor != "next" || len(received) != 1 || len(received[0].Files) != 5 {
		t.Fatalf("retry: %q, %v, %v", cursor, err, received)
	}
	for i, file := range received[0].Files {
		if name := string(rune('a' + i)); file.Name != name || string(file.Body) != name {
			t.Fatalf("file %d: %+v", i, file)
		}
	}
}

type timeoutTransport func(*http.Request) (*http.Response, error)

func (f timeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWeChatRequestTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := runtimesettings.DefaultLimits()
		adapter := New("https://api.test", "https://cdn.test", "token", "peer", func() runtimesettings.Limits { return limits })
		limits.HTTPTimeout = 3 * time.Second
		limits.WeChatPollTimeout = 74 * time.Second
		ctx := transferidle.WithTimeout(t.Context(), 55*time.Second)
		var sent, uploads, downloads int
		adapter.client.http.Transport = timeoutTransport(func(r *http.Request) (*http.Response, error) {
			want := limits.HTTPTimeout
			body := "{}"
			switch r.URL.Path {
			case pathGetUploadURL:
				body = `{"upload_param":"fixture"}`
			case "/upload":
				uploads++
				if r.ContentLength != 16 {
					t.Fatalf("encrypted body length %d", r.ContentLength)
				}
				for range 8 {
					time.Sleep(45 * time.Second)
					if _, err := io.ReadFull(r.Body, make([]byte, 2)); err != nil || r.Context().Err() != nil {
						t.Fatalf("active upload failed: %v, %v", err, r.Context().Err())
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			case "/download":
				downloads++
				reader, writer := io.Pipe()
				go func() {
					defer writer.Close()
					for range 8 {
						time.Sleep(45 * time.Second)
						if _, err := io.WriteString(writer, "x"); err != nil {
							return
						}
					}
				}()
				return &http.Response{StatusCode: http.StatusOK, Body: reader}, nil
			case pathSendMessage:
				sent++
			case pathGetUpdates:
				want = limits.WeChatPollTimeout
			default:
				t.Fatalf("unexpected request to %s", r.URL.Path)
			}
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) != want {
				t.Fatalf("%s timeout = %v, want %v", r.URL.Path, time.Until(deadline), want)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		file := wire.File{Type: wire.AttachmentFile, Name: "file.txt", Body: []byte("file")}
		if err := adapter.SendFile(ctx, wire.SendOptions{ContextToken: "context"}, file); err != nil || sent != 1 || uploads != 1 {
			t.Fatalf("sent=%d, uploads=%d, err=%v", sent, uploads, err)
		}
		if data, err := adapter.client.downloadCDN(ctx, adapter.client.downloadURL("fixture"), 32); err != nil || downloads != 1 || string(data) != "xxxxxxxx" {
			t.Fatalf("download %q, %v (%d attempts)", data, err, downloads)
		}
		for _, delay := range []time.Duration{74 * time.Second, 2 * time.Second} {
			limits.WeChatPollTimeout = delay
			if _, err := adapter.client.getUpdates(ctx, "token", ""); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestWeChatCDNIdleAndParentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := runtimesettings.DefaultLimits()
		adapter := New("https://api.test", "https://cdn.test", "token", "peer", func() runtimesettings.Limits { return limits })
		var attempts int
		adapter.client.http.Transport = timeoutTransport(func(r *http.Request) (*http.Response, error) {
			attempts++
			if r.Body != nil {
				time.Sleep(time.Second)
				if _, err := io.ReadFull(r.Body, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		limits.HTTPTimeout = 2 * time.Second
		start := time.Now()
		if _, err := adapter.client.uploadCDN(t.Context(), "https://cdn.test/upload", []byte("file"), ""); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Fatalf("upload %v after %v", err, time.Since(start))
		}
		ctx := transferidle.WithTimeout(t.Context(), 9*time.Second)
		start = time.Now()
		if _, err := adapter.client.downloadCDN(ctx, "https://cdn.test/download", 32); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 9*time.Second {
			t.Fatalf("download %v after %v", err, time.Since(start))
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		start = time.Now()
		if _, err := adapter.client.downloadCDN(ctx, "https://cdn.test/download", 32); !errors.Is(err, context.Canceled) || time.Since(start) != time.Second || attempts != 3 {
			t.Fatalf("cancel %v after %v (%d requests)", err, time.Since(start), attempts)
		}
	})
}

func TestWeChatCDNPlaintextLimitAndRecovery(t *testing.T) {
	key := []byte("0123456789abcdef")
	media := &cdnMedia{EncryptQueryParam: "doc", AESKey: encodeAESKeyBase64(key)}
	msg := wireMessage{MessageID: "77", MessageType: messageFromUser, FromUserID: "peer", ContextToken: "token", ItemList: []messageItem{{Type: itemFile, FileItem: &fileItem{FileName: "report.pdf", Media: media}}}}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	adapter := New("https://api.test", "https://cdn.test", "token", "peer", runtimesettings.DefaultLimits)
	adapter.MaxUploadBytes = func() int64 { return 16 }
	for _, size := range []int{16, 17, 32, 15} {
		encrypted, err := encryptECB(bytes.Repeat([]byte("x"), size), key)
		if err != nil {
			t.Fatal(err)
		}
		adapter.client.http.Transport = timeoutTransport(func(r *http.Request) (*http.Response, error) {
			b := encrypted
			if r.URL.Path == pathGetUpdates {
				b, _ = json.Marshal(getUpdatesResponse{Msgs: []json.RawMessage{raw}, GetUpdatesBuf: "next"})
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
		})
		var got []wire.Inbound
		cursor, err := adapter.Receive(t.Context(), "start", func(v wire.Inbound) error { got = append(got, v); return nil })
		if err != nil || cursor != "next" || len(got) != 1 {
			t.Fatalf("%d: %s, %v, %v", size, cursor, got, err)
		}
		if size <= 16 {
			if len(got[0].Files) != 1 || len(got[0].Files[0].Body) != size {
				t.Fatalf("missing valid %d byte file", size)
			}
		} else if len(got[0].Files) != 0 || !strings.Contains(got[0].Text, "16 bytes") {
			t.Fatalf("missing size error: %+v", got[0])
		}
	}
}
