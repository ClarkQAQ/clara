package wecom

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/channel/wire"
	"github.com/gorilla/websocket"
)

func TestSharedConnectionRoutesChatsAndRepliesInline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	outbound := make(chan frame, 3)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		socket, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.Close()
		var request frame
		if err := socket.ReadJSON(&request); err != nil || request.Cmd != "aibot_subscribe" {
			t.Errorf("subscription %+v, error %v", request, err)
			return
		}
		if err := socket.WriteJSON(command("", request.Headers.ReqID, nil)); err != nil {
			t.Error(err)
			return
		}
		for _, callback := range []struct {
			requestID string
			body      json.RawMessage
		}{
			{"invalid", json.RawMessage(`{"aibotid":"bot","msgid":"1","chattype":"group","from":{"userid":"member"},"msgtype":"text","text":{"content":"ABCD2345"}}`)},
			{"callback-2", json.RawMessage(`{"aibotid":"bot","msgid":"2","chattype":"group","chatid":"group","from":{"userid":"member"},"msgtype":"text","text":{"content":"ABCD2345"}}`)},
			{"callback-3", json.RawMessage(`{"aibotid":"bot","msgid":"3","chattype":"single","from":{"userid":"member"},"msgtype":"text","text":{"content":"hello"}}`)},
		} {
			if err := socket.WriteJSON(command("aibot_msg_callback", callback.requestID, callback.body)); err != nil {
				t.Error(err)
				return
			}
		}
		for socket.ReadJSON(&request) == nil {
			select {
			case outbound <- request:
			case <-ctx.Done():
				return
			}
			if request.Cmd == "aibot_send_msg" {
				if err := socket.WriteJSON(command("", request.Headers.ReqID, nil)); err != nil {
					t.Error(err)
					return
				}
			}
			request = frame{}
		}
	}))
	defer fixture.Close()

	bot := New("ws"+strings.TrimPrefix(fixture.URL, "http"), "bot", "secret", "")
	incoming := make(chan wire.Inbound, 2)
	finished := make(chan error, 1)
	go func() {
		_, err := bot.Receive(ctx, "", func(message wire.Inbound) error {
			if message.Group {
				if err := message.Respond(ctx, "paired"); err != nil {
					return err
				}
			}
			select {
			case incoming <- message:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		finished <- err
	}()
	defer func() {
		cancel()
		<-finished
	}()

	for _, want := range []struct {
		peer, kind, text string
		group            bool
	}{
		{"group", "group", "ABCD2345", true},
		{"member", "single", "hello", false},
	} {
		select {
		case got := <-incoming:
			if got.Peer != want.peer || got.ReplyKey != want.kind || got.PairingText != want.text ||
				got.Group != want.group || !got.Directed {
				t.Errorf("received %+v, want %+v", got, want)
			}
		case <-ctx.Done():
			t.Fatal("shared connection failed to complete callback handling")
		}
	}
	receiveFrame := func() frame {
		t.Helper()
		select {
		case value := <-outbound:
			return value
		case <-ctx.Done():
			t.Fatal("shared connection failed to write frame")
			return frame{}
		}
	}
	reply := receiveFrame()
	var body struct {
		MsgType string `json:"msgtype"`
		Stream  struct {
			Finish  bool
			Content string
		}
	}
	if err := json.Unmarshal(reply.Body, &body); err != nil || reply.Cmd != "aibot_respond_msg" ||
		reply.Headers.ReqID != "callback-2" || body.MsgType != "stream" || !body.Stream.Finish || body.Stream.Content != "paired" {
		t.Fatalf("pairing reply %+v, body %+v, error %v", reply, body, err)
	}

	for _, want := range []struct{ peer, kind string }{{"group", "group"}, {"member", "single"}} {
		route := bot.ForPeer(want.peer)
		if err := route.Send(ctx, want.kind, "message"); err != nil {
			t.Fatal(err)
		}
		if err := route.Close(); err != nil {
			t.Fatal(err)
		}
		sent := receiveFrame()
		var target map[string]json.RawMessage
		if err := json.Unmarshal(sent.Body, &target); err != nil || sent.Cmd != "aibot_send_msg" ||
			string(target["chatid"]) != `"`+want.peer+`"` || string(target["chattype"]) != `"`+want.kind+`"` {
			t.Fatalf("sent frame %+v, target %s, error %v", sent, sent.Body, err)
		}
	}
}
