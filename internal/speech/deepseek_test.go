package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/runtimesettings"
	"clara/internal/toolchannel"
)

func deepSeekChannel(endpoint string) toolchannel.Channel {
	return toolchannel.Channel{
		Kind: toolchannel.Speech, Provider: "deepseek", Endpoint: endpoint, Secret: "test-token",
		FilterMarkdown: true,
		Voice: runtimesettings.Speech{
			Voices:         []runtimesettings.Voice{{Alias: "海星", ID: "stella"}, {Alias: "暗潮", ID: "tide"}},
			RequestTimeout: 3 * time.Second,
		},
	}
}

func TestDeepSeekPCMStreamsAndCountsCompletedText(t *testing.T) {
	first := strings.Repeat("文", 4997) + "。"
	last := "Hi 朋友🙂"
	played := make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/prefix/v1/tools/tts" ||
			r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected TTS request %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Text   string `json:"text"`
			Voice  string `json:"voice_id"`
			Format string `json:"format"`
			Filter bool   `json:"filter_markdown"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Voice != "tide" || body.Format != "pcm" || !body.Filter {
			t.Errorf("invalid DeepSeek TTS request, error = %v", err)
		}
		w.Header().Set("Content-Type", "audio/pcm")
		switch calls.Add(1) {
		case 1:
			if body.Text != first {
				t.Error("first request should end at the sentence boundary")
			}
			_, _ = w.Write([]byte{1, 0, 2})
			w.(http.Flusher).Flush()
			select {
			case <-played:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte{0})
		case 2:
			if body.Text != last {
				t.Errorf("last text = %q", body.Text)
			}
			_, _ = w.Write([]byte{3, 0})
		default:
			t.Error("unexpected request")
		}
	}))
	t.Cleanup(upstream.Close)
	client := New(deepSeekChannel(upstream.URL + "/prefix"))
	var got []byte
	count, err := client.StreamPCM(t.Context(), "暗潮", first+last, func(rate int, pcm []byte) error {
		if rate != 24000 || len(pcm)%2 != 0 {
			t.Errorf("rate = %d, frame length = %d", rate, len(pcm))
		}
		if len(got) == 0 {
			close(played)
		}
		got = append(got, pcm...)
		return nil
	})
	if err != nil || count != 10003 || calls.Load() != 2 || !bytes.Equal(got, []byte{1, 0, 2, 0, 3, 0}) {
		t.Fatalf("audio = %v, calls = %d, characters = %d, error = %v", got, calls.Load(), count, err)
	}
}

func TestDeepSeekPCMInterruptedSegments(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		body     []byte
		maxAudio int64
		want     error
	}{
		{"unreadable", 400, nil, 0, ErrNoText},
		{"busy", 429, nil, 0, ErrBusy},
		{"unavailable", 503, nil, 0, ErrBusy},
		{"timeout", 504, nil, 0, context.DeadlineExceeded},
		{"empty", 200, nil, 0, ErrUnavailable},
		{"incomplete sample", 200, []byte{1, 0, 1}, 0, ErrUnavailable},
		{"audio limit across requests", 200, []byte{1, 0}, 2, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || len(body) > 64<<10 {
					t.Errorf("body length = %d, error = %v", len(body), err)
				}
				w.Header().Set("Content-Type", "audio/pcm")
				if calls.Add(1) == 1 {
					_, _ = w.Write([]byte{1, 0})
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write(tc.body)
			}))
			t.Cleanup(upstream.Close)
			ch := deepSeekChannel(upstream.URL)
			ch.Voice.MaxAudioBytes = tc.maxAudio
			count, err := New(ch).StreamPCM(t.Context(), "", strings.Repeat("<", 10001), nil)
			if !errors.Is(err, tc.want) || calls.Load() != 2 || count != 10000 {
				t.Fatalf("characters = %d, calls = %d, error = %v", count, calls.Load(), err)
			}
		})
	}
}

func TestDeepSeekPCMTruncatedResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("Content-Length", "4")
		_, _ = w.Write([]byte{1, 0})
	}))
	t.Cleanup(upstream.Close)
	count, err := New(deepSeekChannel(upstream.URL)).StreamPCM(t.Context(), "", "短句。", nil)
	if !errors.Is(err, ErrUnavailable) || count != 0 {
		t.Fatalf("characters = %d, error = %v", count, err)
	}
}
