package speech

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/runtimesettings"
	"clara/internal/toolchannel"
)

func audioChannel(url string) toolchannel.Channel {
	return toolchannel.Channel{
		Kind: toolchannel.Speech, Provider: "audiocpp", Endpoint: url + "/v1", Model: "read",
		Voice: runtimesettings.Speech{Voices: []runtimesettings.Voice{
			{Alias: "native", ID: "same", Builtin: true}, {Alias: "preset", ID: "same"}, {Alias: "server"},
		}, RequestTimeout: 3 * time.Second},
	}
}

func TestAudioCPPStreamingVoices(t *testing.T) {
	pcm := bytes.Repeat([]byte{3, 0, 5, 0}, 20000)
	wav, err := EncodeWAV(pcm, 22050)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint16(wav[22:], 2)
	binary.LittleEndian.PutUint32(wav[28:], 22050*4)
	binary.LittleEndian.PutUint16(wav[32:], 4)
	encode := base64.StdEncoding.EncodeToString
	first := make(chan struct{})
	var calls, catalogs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			catalogs.Add(1)
			io.WriteString(w, `{"data":[{"id":"read","task":"tts","mode":"streaming","loaded":false}]}`)
			return
		}
		var body struct {
			Model, Input string
			Voice        *string
			Request      struct {
				Text  string
				Voice string `json:"voice_id"`
			}
			Stream string `json:"stream_format"`
			Format string `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "read" {
			t.Error(body, err)
		}
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			if r.URL.Path != "/v1/tasks/stream" || body.Voice != nil || body.Request.Text != "测试" || body.Request.Voice != "same" || body.Stream != "sse" {
				t.Error(r.URL, body)
			}
			fmt.Fprintf(w, "data: {\"type\":\"task.stream.event\",\"event\":{\"audio\":%q}}\n\n", encode(wav))
			w.(http.Flusher).Flush()
			select {
			case <-first:
			case <-r.Context().Done():
				return
			}
			fmt.Fprintf(w, "data: {\"type\":\"task.stream.done\",\"result\":{\"audio\":%q}}\n\n", encode(wav))
		case 2, 3, 4:
			if r.URL.Path != "/v1/audio/speech" || body.Input != "测试" || body.Request.Voice != "" {
				t.Error(r.URL, body)
			}
			if n == 4 && body.Voice != nil || n != 4 && (body.Voice == nil || *body.Voice != "same") {
				t.Error("wrong preset")
			}
			if n == 2 {
				if body.Stream != "" || body.Format != "" {
					t.Error("expected regular WAV")
				}
				w.Header().Set("Content-Type", "audio/wav")
				w.Write(wav)
				return
			}
			if body.Stream != "sse" || body.Format != "pcm" {
				t.Error(body)
			}
			fmt.Fprintf(w, "data: {\"type\":\"speech.audio.delta\",\"audio\":%q}\n\ndata: {\"type\":\"speech.audio.done\"}\n\n", encode(pcm))
		default:
			t.Error("unexpected retry")
		}
	}))
	defer server.Close()
	ch := audioChannel(server.URL)
	c := New(ch)
	other := ch
	other.Model = "other"
	if c.CacheRevision("native") == c.CacheRevision("preset") || c.CacheRevision("native") == New(other).CacheRevision("native") {
		t.Fatal("shared voice/model cache")
	}
	for i, alias := range []string{"native", "preset", "preset", "server"} {
		if i == 1 {
			c = New(ch)
		}
		if i == 3 {
			ch.Voice.SampleRate, ch.Voice.Channels = 22050, 2
			c = New(ch)
		}
		var out bytes.Buffer
		n, err := c.StreamPlayback(t.Context(), alias, "测试", func(rate int, data []byte, wait bool) error {
			if len(data) > pcmChunk || wait || rate != 22050 {
				t.Errorf("invalid output rate=%d bytes=%d wait=%t", rate, len(data), wait)
			}
			if i == 0 && out.Len() == 0 {
				close(first)
			}
			out.Write(data)
			return nil
		})
		if err != nil || n != 4 || !bytes.Equal(out.Bytes(), bytes.Repeat([]byte{4, 0}, 20000)) {
			t.Fatalf("%s: bytes=%d usage=%d err=%v", alias, out.Len(), n, err)
		}
	}
	if catalogs.Load() != 3 || calls.Load() != 4 {
		t.Fatalf("models=%d requests=%d", catalogs.Load(), calls.Load())
	}
}

func TestAudioCPPStreamRecovery(t *testing.T) {
	wav, err := EncodeWAV([]byte{1, 0, 2, 0}, 24000)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(wav)
	for _, tc := range []struct {
		name                 string
		limit                int64
		wantCalls, wantBytes int
	}{
		{"unsupported", 4, 2, 4},
		{"result only", 4, 1, 4},
		{"truncated", 4, 1, 4},
		{"oversized", 3, 1, 0},
		{"canceled", 4, 1, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					io.WriteString(w, `{"data":[{"id":"read","task":"tts","mode":"streaming"}]}`)
					return
				}
				calls.Add(1)
				if r.URL.Path == "/v1/tasks/run" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"audio":%q}`, encoded)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch tc.name {
				case "unsupported":
					http.NotFound(w, r)
				case "result only":
					fmt.Fprintf(w, "data: {\"type\":\"task.stream.done\",\"result\":{\"audio\":%q}}\n\n", encoded)
				default:
					fmt.Fprintf(w, "data: {\"type\":\"task.stream.event\",\"event\":{\"audio\":%q}}\n\n", encoded)
				}
			}))
			defer server.Close()
			ch := audioChannel(server.URL)
			ch.Voice.MaxAudioBytes = tc.limit
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			size := 0
			n, err := New(ch).StreamPCM(ctx, "", "X", func(_ int, data []byte) error {
				size += len(data)
				if tc.name == "canceled" {
					cancel()
				}
				return ctx.Err()
			})
			if tc.name == "unsupported" || tc.name == "result only" {
				if err != nil || n != 1 {
					t.Fatalf("usage=%d err=%v", n, err)
				}
			} else if err == nil || n != 0 || tc.name == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("usage=%d err=%v", n, err)
			}
			if size != tc.wantBytes || int(calls.Load()) != tc.wantCalls {
				t.Fatalf("bytes=%d requests=%d", size, calls.Load())
			}
		})
	}
}
