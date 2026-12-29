package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

type acpWire struct {
	io.Writer
	chunks atomic.Int32
}

func (w *acpWire) Write(line []byte) (int, error) {
	if bytes.Contains(line, []byte(acpChunkMethod)) {
		w.chunks.Add(1)
	}
	return w.Writer.Write(line)
}

func TestACPLargeExtensionRoundTrip(t *testing.T) {
	const method = "_dev.claracode/fixture"
	value := strings.Repeat("界", (10<<20)/3+1) + "tail"
	handler := func(_ context.Context, m string, p json.RawMessage) (any, error) {
		if m != method {
			t.Errorf("unexpected method: %s", m)
		}
		return p, nil
	}
	server, err := NewACPServer(ACPServerConfig{
		Extension: handler,
		Open:      func(context.Context, string, string, []sdk.McpServer) (ACPBinding, error) { return ACPBinding{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, peer := net.Pipe()
	defer agent.Close()
	defer peer.Close()
	done := make(chan error, 1)
	wire := &acpWire{Writer: agent}
	go func() { done <- server.Serve(t.Context(), agent, wire); agent.Close() }()
	callbacks := &clientCallbacks{updates: map[sdk.SessionId]*sessionBuffer{}}
	conn := sdk.NewClientSideConnection(callbacks, peer, newACPFrameReader(peer))
	info, err := conn.Initialize(t.Context(), sdk.InitializeRequest{
		ProtocolVersion:    sdk.ProtocolVersionNumber,
		ClientCapabilities: sdk.ClientCapabilities{Meta: map[string]any{ACPFrameCapability: true}},
	})
	if err != nil || info.AgentCapabilities.Meta[ACPFrameCapability] != true {
		t.Fatalf("frame negotiation: %v", err)
	}
	for _, text := range []string{value, "next"} {
		response, err := conn.CallExtension(t.Context(), method, map[string]string{"result": text})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(response, &got); err != nil || got["result"] != text {
			t.Fatalf("received %d of %d bytes: %v", len(got["result"]), len(text), err)
		}
	}
	if n := wire.chunks.Load(); n != 3 {
		t.Fatalf("large response used %d fragments", n)
	}
	const id = "history"
	updates := callbacks.ensure(id).updates
	text := strings.Repeat("界", ACPTextPage/3+10)
	for _, update := range []sdk.SessionUpdate{
		sdk.UpdateUserMessageText(text), sdk.UpdateAgentMessageText(text), sdk.UpdateAgentThoughtText(text),
	} {
		if err := server.SendUpdate(t.Context(), id, update); err != nil {
			t.Fatal(err)
		}
		var joined strings.Builder
		for range 2 {
			part := <-updates
			content := acpUpdateText(&part)
			if content == nil || *content == nil || len((*content).Text) > ACPTextPage {
				t.Fatal("invalid text page")
			}
			joined.WriteString((*content).Text)
		}
		if joined.String() != text || (*acpUpdateText(&update)).Text != text {
			t.Fatal("text pages lost UTF-8 data or changed the input")
		}
	}
	peer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestACPFrameChunksPreserveToolAndHistory(t *testing.T) {
	server := &ACPServer{}
	data := strings.Repeat("界", oldACPScannerBytes/3+1) + "terminal-marker"
	for _, frame := range []any{
		sdk.SessionNotification{SessionId: "s", Update: sdk.UpdateToolCall("id", sdk.WithUpdateContent([]sdk.ToolCallContent{sdk.ToolContent(sdk.TextBlock(data))}))},
		map[string]any{"id": json.RawMessage("9007199254740993"), "result": map[string]any{"turns": []map[string]string{{"prompt": data}}}},
	} {
		line, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		line = append(line, '\n')
		var wire bytes.Buffer
		send := acpFrameWriter{&wire, server}
		server.client.Meta = nil
		if _, err := send.Write(line); err != nil || !bytes.Equal(wire.Bytes(), line) {
			t.Fatal("unnegotiated message changed")
		}
		wire.Reset()
		server.client.Meta = map[string]any{ACPFrameCapability: true}
		if n, err := send.Write(line); n != len(line) || err != nil {
			t.Fatalf("sent %d: %v", n, err)
		}
		parts := bytes.Split(bytes.TrimSpace(wire.Bytes()), []byte{'\n'})
		if len(parts) < 3 {
			t.Fatal("missing fragments")
		}
		for _, part := range parts {
			if len(part) >= oldACPScannerBytes || !json.Valid(part) {
				t.Fatal("invalid wire fragment")
			}
		}
		lost := append(bytes.Clone(parts[0]), '\n')
		if _, err := io.ReadAll(newACPFrameReader(bytes.NewReader(lost))); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("incomplete frame: %v", err)
		}
		if _, err := io.ReadAll(newACPFrameReader(bytes.NewReader(parts[1]))); err == nil {
			t.Fatal("missing first fragment accepted")
		}
		got, err := io.ReadAll(newACPFrameReader(&wire))
		if err != nil || !bytes.Equal(got, line) {
			t.Fatalf("reassembly changed data: %v", err)
		}
	}
}
