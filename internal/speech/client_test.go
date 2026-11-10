package speech

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"clara-cloud/internal/config"
)

func testClient(rawURL string) *Client {
	return New(config.Env{
		SpeechHTTPURL:        rawURL,
		SpeechVoices:         []string{"clara:voice-a,warm:voice-b"},
		SpeechDefaultVoice:   "clara",
		SpeechInstruction:    "Speak warmly.",
		SpeechCFGScale:       1.25,
		SpeechSeed:           7,
		SpeechRequestTimeout: 5 * time.Second,
		SpeechMaxAudioBytes:  1 << 20,
	})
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

	bad := New(config.Env{
		SpeechHTTPURL: "http://127.0.0.1:8137",
		SpeechVoices:  []string{"clara:one,clara:two"},
	})
	if bad.Error() == "" || !strings.Contains(bad.Error(), "duplicate") {
		t.Fatalf("duplicate alias error = %q", bad.Error())
	}
}

func TestUnicodeVoiceAliases(t *testing.T) {
	client := New(config.Env{
		SpeechHTTPURL:      "http://127.0.0.1:8137",
		SpeechVoices:       []string{"默认:clara,温暖:voice-b"},
		SpeechDefaultVoice: "默认",
	})
	if err := client.Error(); err != "" {
		t.Fatal(err)
	}
	if aliases := client.Aliases(); len(aliases) != 2 || aliases[0] != "默认" || aliases[1] != "温暖" {
		t.Fatalf("aliases = %v", aliases)
	}
	if target, err := client.Resolve("温暖"); err != nil || target != "voice-b" {
		t.Fatalf("Resolve(温暖) = %q, %v", target, err)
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
		{entry: "默 认:clara", want: `invalid alias "默 认"`},
		{entry: "默认:声音", want: `invalid voice id "声音"`},
	} {
		client := New(config.Env{
			SpeechHTTPURL: "http://127.0.0.1:8137",
			SpeechVoices:  []string{test.entry},
		})
		if !strings.Contains(client.Error(), test.want) {
			t.Errorf("%q error = %q, want %q", test.entry, client.Error(), test.want)
		}
	}
}

func TestVoiceAliasCharactersAndLength(t *testing.T) {
	for alias, want := range map[string]bool{
		"默认":                    true,
		"warm_voice-2":          true,
		"e\u0301":               true,
		"默 认":                   false,
		"默,认":                   false,
		"默:认":                   false,
		"":                      false,
		strings.Repeat("音", 65): false,
	} {
		if got := validVoiceAlias(alias); got != want {
			t.Errorf("validVoiceAlias(%q) = %v, want %v", alias, got, want)
		}
	}
	if voiceID.MatchString("声音") {
		t.Fatal("Unicode voice id was accepted")
	}
	if !voiceID.MatchString("voice_1-a") {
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
	result, err := client.SynthesizeHTTP(context.Background(), "clara", "你好。", Options{
		Instruction: &instruction, Seed: &seed,
		Temperature: &temperature, TopK: &topK, TopP: &topP,
		RepetitionPenalty: &penalty, MaxNewTokens: &maxTokens, SplitChars: &split,
	}, func(chunk []byte) error {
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
		"text": "你好。", "voice_id": "voice-a", "instruction": instruction,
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
	_, err := testClient(server.URL).SynthesizeHTTP(context.Background(), "", "hello", Options{}, nil)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("error = %v, want ErrBusy", err)
	}
}

func TestRealtimeSynthesisUsesWebSocketProtocol(t *testing.T) {
	var (
		mu       sync.Mutex
		started  map[string]any
		spoken   string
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
		mu.Unlock()
		writeEvent(map[string]any{"type": "speaking", "text": end.Text})
		_ = connection.WriteMessage(websocket.BinaryMessage, []byte{1, 0, 2, 0})
		_ = connection.WriteMessage(websocket.BinaryMessage, []byte{3, 0})
		writeEvent(map[string]any{"type": "done"})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	client := New(config.Env{
		SpeechHTTPURL:        server.URL,
		SpeechWSURL:          wsURL,
		SpeechVoices:         []string{"clara:voice-a"},
		SpeechDefaultVoice:   "clara",
		SpeechInstruction:    "Speak warmly.",
		SpeechCFGScale:       1,
		SpeechSeed:           42,
		SpeechRequestTimeout: 5 * time.Second,
	})
	var audio []byte
	result, err := client.SynthesizeRealtime(context.Background(), "", "实时测试。", Options{}, func(chunk []byte) error {
		audio = append(audio, chunk...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(audio) != string([]byte{1, 0, 2, 0, 3, 0}) || result.AudioBytes != 6 {
		t.Fatalf("audio=%v result=%+v", audio, result)
	}
	mu.Lock()
	defer mu.Unlock()
	if started["type"] != "start" || started["voice_id"] != "voice-a" || spoken != "实时测试。" {
		t.Fatalf("start=%v spoken=%q", started, spoken)
	}
}

func TestLiveSynthesisFallsBackToHTTPWhenWebSocketIsUnavailable(t *testing.T) {
	var httpCalls int
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/audio/speech":
			httpCalls++
			writer.Header().Set("Content-Type", "audio/pcm")
			writer.Header().Set("X-Sample-Rate", "24000")
			writer.Header().Set("X-Sample-Format", "s16le")
			_, _ = writer.Write([]byte{1, 0, 2, 0})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client := New(config.Env{
		SpeechHTTPURL:        server.URL,
		SpeechWSURL:          "ws" + strings.TrimPrefix(server.URL, "http") + "/missing",
		SpeechVoices:         []string{"clara:voice-a"},
		SpeechDefaultVoice:   "clara",
		SpeechInstruction:    "Speak warmly.",
		SpeechCFGScale:       1,
		SpeechSeed:           42,
		SpeechRequestTimeout: 5 * time.Second,
	})
	var audio []byte
	result, err := client.SynthesizeLive(context.Background(), "", "fallback", Options{}, func(chunk []byte) error {
		audio = append(audio, chunk...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Transport != "http" || httpCalls != 1 || string(audio) != string([]byte{1, 0, 2, 0}) {
		t.Fatalf("result=%+v calls=%d audio=%v", result, httpCalls, audio)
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
	client := New(config.Env{
		SpeechHTTPURL: server.URL,
		SpeechWSURL:   "ws" + strings.TrimPrefix(server.URL, "http"),
		SpeechVoices:  []string{"clara:voice-a"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := client.SynthesizeRealtime(ctx, "", "cancel me", Options{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("server did not observe the WebSocket close")
	}
}
