package tts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"clara/pkg/tool/audio"
)

func breezeChannel(endpoint, wsURL string) Config {
	return Config{
		Provider: "breeze", Endpoint: endpoint, WSURL: wsURL,
		Voice: audio.VoiceConfig{
			Voices:       []audio.Voice{{Alias: "clara", ID: "voice-a"}, {Alias: "warm", ID: "voice-b"}},
			DefaultVoice: "clara", Instruction: "Speak warmly.", CFGScale: 1.25, Seed: 7,
			RequestTimeout: 5 * time.Second, MaxAudioBytes: 1 << 20,
		},
	}
}

func testClient(rawURL string) *Client {
	return New(breezeChannel(rawURL, ""))
}

func TestConfiguredWebSocketURLSchemes(t *testing.T) {
	const address = "://[fd00::7]:8765/speech%2flive/%74urn?voice=one%2btwo&mode=+&voice=backup"
	for _, test := range []struct {
		scheme string
		want   string
	}{
		{scheme: "http", want: "ws"},
		{scheme: "https", want: "wss"},
		{scheme: "ws", want: "ws"},
		{scheme: "wss", want: "wss"},
	} {
		t.Run(test.scheme, func(t *testing.T) {
			client := New(breezeChannel("http://127.0.0.1:8137", test.scheme+address))
			if !client.Enabled() || client.Error() != "" {
				t.Fatalf("enabled=%t error=%q", client.Enabled(), client.Error())
			}
			if got, err := client.websocketURL(t.Context()); err != nil || got != test.want+address {
				t.Fatalf("WebSocket URL = %q, %v, want %q", got, err, test.want+address)
			}
		})
	}
}

func TestConfiguredWebSocketURLRejectsInvalidInput(t *testing.T) {
	for _, test := range []struct {
		name    string
		address string
	}{
		{name: "unsupported scheme", address: "ftp://breeze.example:8765/speech"},
		{name: "missing host", address: "ws:///speech"},
		{name: "port without hostname", address: "http://:8765/speech"},
		{name: "invalid escape", address: "https://breeze.example:8765/speech%zz"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New(breezeChannel("http://127.0.0.1:8137", test.address))
			if client.Enabled() || !strings.Contains(client.Error(), "WebSocket URL") {
				t.Fatalf("enabled=%t error=%q", client.Enabled(), client.Error())
			}
		})
	}
}

func TestAliasesUseTwoFieldsAndRejectDuplicates(t *testing.T) {
	client := testClient("http://127.0.0.1:8137")
	if got := client.Aliases(); len(got) != 2 || got[0] != "clara" || got[1] != "warm" {
		t.Fatalf("aliases = %v", got)
	}
	target, err := client.Resolve("warm")
	if err != nil || target != "voice-b" {
		t.Fatalf("Resolve(warm) = %q, %v", target, err)
	}

	ch := breezeChannel("http://127.0.0.1:8137", "")
	ch.Voice.Voices[1].Alias = "clara"
	bad := New(ch)
	if bad.Error() == "" || !strings.Contains(bad.Error(), "duplicate") {
		t.Fatalf("duplicate alias error = %q", bad.Error())
	}
}

func TestUnicodeVoiceAliases(t *testing.T) {
	ch := breezeChannel("http://127.0.0.1:8137", "")
	ch.Voice.Voices = []audio.Voice{{Alias: "默认", ID: "clara"}, {Alias: "温暖", ID: "voice-b"}}
	ch.Voice.DefaultVoice = "默认"
	client := New(ch)
	if err := client.Error(); err != "" {
		t.Fatal(err)
	}
	if aliases := client.Aliases(); len(aliases) != 2 || aliases[0] != "\u9ed8\u8ba4" || aliases[1] != "\u6e29\u6696" {
		t.Fatalf("aliases = %v", aliases)
	}
	if target, err := client.Resolve("\u6e29\u6696"); err != nil || target != "voice-b" {
		t.Fatalf("Resolve(\u6e29\u6696) = %q, %v", target, err)
	}
	if target, err := client.Resolve(""); err != nil || target != "clara" {
		t.Fatalf("Resolve(default) = %q, %v", target, err)
	}
}

func TestVoiceValidationNamesTheInvalidSide(t *testing.T) {
	for _, test := range []struct {
		entry string
		want  string
	}{
		{entry: "\u9ed8 \u8ba4:clara", want: "invalid alias \"\u9ed8 \u8ba4\""},
		{entry: "\u9ed8\u8ba4:\u58f0\u97f3", want: "invalid voice id \"\u58f0\u97f3\""},
	} {
		ch := breezeChannel("http://127.0.0.1:8137", "")
		alias, id, _ := strings.Cut(test.entry, ":")
		ch.Voice.Voices[0] = audio.Voice{Alias: alias, ID: id}
		client := New(ch)
		if !strings.Contains(client.Error(), test.want) {
			t.Errorf("%q error = %q, want %q", test.entry, client.Error(), test.want)
		}
	}
}

func TestVoiceAliasCharactersAndLength(t *testing.T) {
	for alias, want := range map[string]bool{
		"\u9ed8\u8ba4":               true,
		"warm_voice-2":               true,
		"e\u0301":                    true,
		"\u9ed8 \u8ba4":              false,
		"\u9ed8,\u8ba4":              false,
		"\u9ed8:\u8ba4":              false,
		"":                           false,
		strings.Repeat("\u97f3", 65): false,
	} {
		if got := audio.ValidVoiceAlias(alias); got != want {
			t.Errorf("validVoiceAlias(%q) = %v, want %v", alias, got, want)
		}
	}
	if audio.ValidVoiceID("\u58f0\u97f3") {
		t.Fatal("Unicode voice id was accepted")
	}
	if !audio.ValidVoiceID("voice_1-a") {
		t.Fatal("valid Breeze voice id was rejected")
	}
}

func TestHTTPSynthesisStreamsPCMAndSendsNativeFields(t *testing.T) {
	var form url.Values
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/audio/speech" {
			http.NotFound(writer, request)
			return
		}
		if err := request.ParseForm(); err != nil {
			t.Error(err)
		}
		form = request.Form
		writer.Header().Set("Content-Type", "audio/pcm")
		writer.Header().Set("X-Sample-Rate", "24000")
		writer.Header().Set("X-Sample-Format", "s16le")
		_, _ = writer.Write([]byte{1, 0, 2, 0})
		if flusher, ok := writer.(http.Flusher); ok {
			flusher.Flush()
		}
		_, _ = writer.Write([]byte{3, 0})
	}))
	defer server.Close()

	instruction := "Use a whisper."
	seed := 99
	temperature := 0.7
	topK := 31
	topP := 0.85
	penalty := 1.1
	maxTokens := 600
	split := 180
	client := testClient(server.URL)
	var audio []byte
	result, err := client.synthesizeHTTP(context.Background(), "clara", "\u4f60\u597d\u3002", Options{
		Instruction: &instruction, Seed: &seed,
		Temperature: &temperature, TopK: &topK, TopP: &topP,
		RepetitionPenalty: &penalty, MaxNewTokens: &maxTokens, SplitChars: &split,
	}, func(_ int, chunk []byte) error {
		audio = append(audio, chunk...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(audio) != string([]byte{1, 0, 2, 0, 3, 0}) {
		t.Fatalf("audio = %v", audio)
	}
	if result.SampleRate != 24000 || result.AudioBytes != 6 || result.AudioDuration <= 0 {
		t.Fatalf("result = %+v", result)
	}
	for key, want := range map[string]string{
		"text": "\u4f60\u597d\u3002", "voice_id": "voice-a", "instruction": instruction,
		"cfg_scale": "1.25", "seed": "99", "temperature": "0.7",
		"top_k": "31", "top_p": "0.85", "repetition_penalty": "1.1",
		"max_new_tokens": "600", "split_chars": "180",
	} {
		if got := form.Get(key); got != want {
			t.Fatalf("form %s = %q, want %q", key, got, want)
		}
	}
}

func TestHTTPBusyIsReportedSeparately(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(writer, `{"error":"busy"}`)
	}))
	defer server.Close()
	_, err := testClient(server.URL).synthesizeHTTP(context.Background(), "", "hello", Options{}, nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("error = %v, want ErrBusy", err)
	}
}

func TestRealtimeSynthesisUsesWebSocketProtocol(t *testing.T) {
	var (
		mu       sync.Mutex
		started  map[string]any
		spoken   string
		uri      string
		upgrader websocket.Upgrader
	)
	upgrader.CheckOrigin = func(*http.Request) bool { return true }
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		writeEvent := func(value any) { _ = connection.WriteJSON(value) }
		writeEvent(map[string]any{"type": "ready", "sample_rate": 24000, "format": "s16le"})
		_, data, _ := connection.ReadMessage()
		var begin map[string]any
		_ = json.Unmarshal(data, &begin)
		mu.Lock()
		started = begin
		mu.Unlock()
		writeEvent(map[string]any{"type": "started", "voice_id": "voice-a"})
		_, data, _ = connection.ReadMessage()
		var end struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(data, &end)
		mu.Lock()
		spoken = end.Text
		uri = request.RequestURI
		mu.Unlock()
		writeEvent(map[string]any{"type": "speaking", "text": end.Text})
		_ = connection.WriteMessage(websocket.BinaryMessage, []byte{1, 0, 2, 0})
		_ = connection.WriteMessage(websocket.BinaryMessage, []byte{3, 0})
		writeEvent(map[string]any{"type": "done"})
	}))
	defer server.Close()

	wsPort := server.Listener.Addr().(*net.TCPAddr).Port
	health := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/health" {
			http.NotFound(writer, request)
			return
		}
		_ = json.NewEncoder(writer).Encode(healthResponse{Status: "ok", WSPort: wsPort})
	}))
	defer health.Close()

	const escapedURI = "/speech%2flive/%74urn?voice=one%2btwo&mode=+"
	for _, test := range []struct {
		name    string
		wsURL   string
		wantURI string
	}{
		{name: "HTTP URL shorthand", wsURL: server.URL + escapedURI, wantURI: escapedURI},
		{name: "health discovery", wantURI: "/"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New(breezeChannel(health.URL, test.wsURL))
			var audio []byte
			message := "\u5b9e\u65f6\u6d4b\u8bd5\u3002" + test.name
			result, err := client.synthesizeRealtime(t.Context(), "", message, Options{}, func(_ int, chunk []byte) error {
				audio = append(audio, chunk...)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if string(audio) != string([]byte{1, 0, 2, 0, 3, 0}) || result.AudioBytes != 6 || result.Transport != "websocket" {
				t.Fatalf("audio=%v result=%+v", audio, result)
			}
			mu.Lock()
			defer mu.Unlock()
			if started["type"] != "start" || started["voice_id"] != "voice-a" || spoken != message || uri != test.wantURI {
				t.Fatalf("start=%v spoken=%q uri=%q, want message=%q uri=%q", started, spoken, uri, message, test.wantURI)
			}
		})
	}
}

func TestLiveSynthesisFallsBackToHTTPWhenWebSocketIsUnavailable(t *testing.T) {
	for _, test := range []struct {
		name            string
		wsPath          string
		wantHealthCalls int32
	}{
		{name: "failed WebSocket upgrade", wsPath: "/missing"},
		{name: "health reports no WebSocket port", wantHealthCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var healthCalls, httpCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/health":
					healthCalls.Add(1)
					_ = json.NewEncoder(writer).Encode(healthResponse{Status: "ok"})
				case "/v1/audio/speech":
					httpCalls.Add(1)
					writer.Header().Set("Content-Type", "audio/pcm")
					writer.Header().Set("X-Sample-Rate", "24000")
					writer.Header().Set("X-Sample-Format", "s16le")
					_, _ = writer.Write([]byte{1, 0, 2, 0})
				default:
					http.NotFound(writer, request)
				}
			}))
			defer server.Close()
			cfg := breezeChannel(server.URL, "")
			if test.wsPath != "" {
				cfg.WSURL = "ws" + strings.TrimPrefix(server.URL, "http") + test.wsPath
			}
			var audio []byte
			result, err := New(cfg).synthesizeLive(t.Context(), "", "fallback", Options{}, func(_ int, chunk []byte) error {
				audio = append(audio, chunk...)
				return nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.Transport != "http" || string(audio) != string([]byte{1, 0, 2, 0}) {
				t.Fatalf("result=%+v audio=%v", result, audio)
			}
			if gotHealth, gotHTTP := healthCalls.Load(), httpCalls.Load(); gotHealth != test.wantHealthCalls || gotHTTP != 1 {
				t.Fatalf("health calls=%d HTTP synthesis calls=%d, want %d and 1", gotHealth, gotHTTP, test.wantHealthCalls)
			}
		})
	}
}

func TestRealtimeSynthesisCancelsABlockedRead(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		_ = connection.WriteJSON(map[string]any{"type": "ready", "sample_rate": 24000})
		_, _, _ = connection.ReadMessage()
		_ = connection.WriteJSON(map[string]any{"type": "started"})
		_, _, _ = connection.ReadMessage()
		_ = connection.WriteMessage(websocket.BinaryMessage, []byte{1, 0})
		_, _, _ = connection.ReadMessage()
		close(closed)
	}))
	defer server.Close()
	client := New(breezeChannel(server.URL, server.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := client.synthesizeRealtime(ctx, "", "cancel me", Options{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("server did not observe the WebSocket close")
	}
}

func TestBreezeUsesOneDeadlineForProbeAndHandshake(t *testing.T) {
	var fallback atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/speech" {
			fallback.Add(1)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	for _, ws := range []string{"", server.URL + "/ws"} {
		ch := breezeChannel(server.URL, ws)
		ch.Voice.RequestTimeout = 40 * time.Millisecond
		if _, err := New(ch).StreamPCM(t.Context(), "clara", "test", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected channel timeout: %v", err)
		}
	}
	if fallback.Load() != 0 {
		t.Fatal("HTTP fallback started after operation expired")
	}
}
