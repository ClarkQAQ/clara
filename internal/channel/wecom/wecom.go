package wecom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/channel/wire"
	"clara-code/pkg/util/id"
	"github.com/gorilla/websocket"
)

type frame struct {
	Cmd     string `json:"cmd,omitempty"`
	Headers struct {
		ReqID string `json:"req_id"`
	} `json:"headers"`
	Body    json.RawMessage `json:"body,omitempty"`
	ErrCode int             `json:"errcode,omitempty"`
}

func command(name, key string, body any) frame {
	value := frame{Cmd: name}
	value.Headers.ReqID = key
	if body != nil {
		value.Body, _ = json.Marshal(body)
	}
	return value
}

type Adapter struct {
	endpoint, bot, secret, peer string
	mu                          sync.Mutex
	socket                      *websocket.Conn
	acks                        map[string]chan int
}

func New(endpoint, bot, secret, peer string) *Adapter {
	return &Adapter{endpoint: endpoint, bot: bot, secret: secret, peer: peer, acks: map[string]chan int{}}
}

func (a *Adapter) Receive(ctx context.Context, cursor string, emit wire.Receiver) (string, error) {
	socket, _, err := websocket.DefaultDialer.DialContext(ctx, a.endpoint, nil)
	if err != nil {
		return cursor, err
	}
	defer socket.Close()
	socket.SetReadLimit(1 << 20)
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	sub := id.New("subscribe")
	_ = socket.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := socket.WriteJSON(command("aibot_subscribe", sub, map[string]string{"bot_id": a.bot, "secret": a.secret})); err != nil {
		return cursor, err
	}
	_ = socket.SetReadDeadline(time.Now().Add(12 * time.Second))
	var reply frame
	if err := socket.ReadJSON(&reply); err != nil || reply.Headers.ReqID != sub || reply.ErrCode != 0 {
		return cursor, fmt.Errorf("WeCom subscription was not acknowledged")
	}
	a.mu.Lock()
	a.socket = socket
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.socket = nil
		a.mu.Unlock()
	}()
	done := make(chan struct{})
	defer close(done)
	go a.heartbeat(socket, done)
	for {
		_ = socket.SetReadDeadline(time.Now().Add(75 * time.Second))
		var value frame
		if err := socket.ReadJSON(&value); err != nil {
			return cursor, err
		}
		switch value.Cmd {
		case "aibot_msg_callback":
			var message struct {
				ID       string `json:"msgid"`
				Chat     string `json:"chatid"`
				ChatType string `json:"chattype"`
				From     struct {
					User string `json:"userid"`
				}
				Text struct{ Content string }
			}
			if json.Unmarshal(value.Body, &message) != nil {
				continue
			}
			peer := message.Chat
			if peer == "" {
				peer = message.From.User
			}
			if peer != a.peer || strings.TrimSpace(message.Text.Content) == "" {
				continue
			}
			key := message.ID
			if key == "" {
				key = value.Headers.ReqID
			}
			if key == "" {
				continue
			}
			if err := emit(wire.Inbound{ID: key, Peer: peer, Text: message.Text.Content, ReplyKey: message.ChatType}); err != nil {
				return cursor, err
			}
		case "aibot_event_callback":
			if strings.Contains(string(value.Body), `"disconnected_event"`) {
				return cursor, errors.New("WeCom bot connection was replaced")
			}
		default:
			a.mu.Lock()
			if ack := a.acks[value.Headers.ReqID]; ack != nil {
				select {
				case ack <- value.ErrCode:
				default:
				}
			}
			a.mu.Unlock()
		}
	}
}

func (a *Adapter) heartbeat(socket *websocket.Conn, done <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			a.mu.Lock()
			if a.socket == socket {
				_ = socket.SetWriteDeadline(time.Now().Add(10 * time.Second))
				_ = socket.WriteJSON(command("ping", id.New("ping"), nil))
			}
			a.mu.Unlock()
		}
	}
}

func (a *Adapter) Send(ctx context.Context, kind, text string) error {
	if kind != "group" {
		kind = "single"
	}
	runes := []rune(text)
	for len(runes) > 0 {
		n := min(1300, len(runes))
		if err := a.send(ctx, kind, string(runes[:n])); err != nil {
			return err
		}
		runes = runes[n:]
	}
	return nil
}

func (a *Adapter) send(ctx context.Context, kind, text string) error {
	key := id.New("send")
	ack := make(chan int, 1)
	a.mu.Lock()
	if a.socket == nil {
		a.mu.Unlock()
		return wire.ErrUnavailable
	}
	a.acks[key] = ack
	defer func() { a.mu.Lock(); delete(a.acks, key); a.mu.Unlock() }()
	_ = a.socket.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := a.socket.WriteJSON(command("aibot_send_msg", key, map[string]any{"chatid": a.peer, "chattype": kind, "msgtype": "markdown", "markdown": map[string]string{"content": text}}))
	a.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case code := <-ack:
		if code != 0 {
			return fmt.Errorf("WeCom rejected delivery with code %d", code)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Adapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.socket != nil {
		return a.socket.Close()
	}
	return nil
}
