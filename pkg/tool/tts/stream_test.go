package tts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/tool/audio"
	"clara/pkg/util/cache"
	"github.com/gorilla/websocket"
)

func TestStreamPCMDeliversHTTPAudioBeforeCompletion(t *testing.T) {
	firstFrame := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("X-Sample-Rate", "22050")
		_, _ = w.Write([]byte{1, 0, 2})
		w.(http.Flusher).Flush()
		select {
		case <-firstFrame:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte{0, 3, 0})
	}))
	t.Cleanup(server.Close)
	ch := breezeChannel(server.URL, server.URL+"/websocket")
	ch.Voice.RequestTimeout = time.Second
	client := New(ch)
	var got []byte
	_, err := client.StreamPCM(t.Context(), "", "audio", func(sampleRate int, pcm []byte) error {
		if sampleRate != 22050 || len(pcm)%2 != 0 {
			t.Fatalf("sample rate = %d, frame length = %d", sampleRate, len(pcm))
		}
		if len(got) == 0 {
			if !bytes.Equal(pcm, []byte{1, 0}) {
				t.Fatalf("first frame = %v", pcm)
			}
			close(firstFrame)
		}
		got = append(got, pcm...)
		return nil
	})
	if err != nil || !bytes.Equal(got, []byte{1, 0, 2, 0, 3, 0}) {
		t.Fatalf("PCM = %v, error = %v", got, err)
	}
}

func TestPlaybackWithoutWebSocketSkipsDiscovery(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/speech" {
			t.Errorf("unexpected playback request to %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "audio/pcm")
		_, _ = w.Write([]byte{1, 0})
	}))
	t.Cleanup(upstream.Close)
	client := testClient(upstream.URL)
	var got []byte
	units, err := client.StreamPlayback(t.Context(), "", "hello", func(_ int, pcm []byte, wait bool) error {
		if !wait {
			t.Error("HTTP playback started before completion")
		}
		got = append(got, pcm...)
		return nil
	})
	if err != nil || calls.Load() != 1 || units != 5 || !bytes.Equal(got, []byte{1, 0}) {
		t.Fatalf("calls=%d units=%d audio=%v err=%v", calls.Load(), units, got, err)
	}
}

func TestStreamPCMWebSocketFramingAndFallback(t *testing.T) {
	largeAudio := bytes.Repeat([]byte{1, 0}, pcmChunk)
	firstSample := []byte{1, 0}
	completed := map[string]string{"type": "done"}
	failed := map[string]string{"type": "error", "message": "synthesis failed"}
	failedToSend := errors.New("send failed")
	for _, tc := range []struct {
		name           string
		frames         []any
		httpBody       []byte
		wantPCM        []byte
		wantSampleRate int
		wantFallback   bool
		maxAudio       int64
		emitError      error
		wantError      error
	}{
		{
			name: "large odd frames and negotiated sample rate",
			frames: []any{map[string]any{"type": "speaking", "sample_rate": 32000},
				largeAudio[:len(largeAudio)-1], largeAudio[len(largeAudio)-1:], completed},
			wantPCM: largeAudio, wantSampleRate: 32000,
		},
		{
			name:   "fallback after an unpaired byte",
			frames: []any{[]byte{9}, failed}, httpBody: firstSample,
			wantPCM: firstSample, wantSampleRate: 22050, wantFallback: true,
		},
		{
			name:   "fallback after unsupported sample format",
			frames: []any{map[string]string{"type": "speaking", "format": "f32le"}, firstSample, completed}, httpBody: firstSample,
			wantPCM: firstSample, wantSampleRate: 22050, wantFallback: true,
		},
		{
			name:   "no fallback after first sample",
			frames: []any{firstSample, failed}, wantPCM: firstSample,
			wantSampleRate: 24000, wantError: ErrUnavailable,
		},
		{
			name:   "no fallback after send failure",
			frames: []any{firstSample, completed}, wantPCM: firstSample,
			wantSampleRate: 24000, emitError: failedToSend, wantError: failedToSend,
		},
		{
			name:    "sample rate cannot change after first sample",
			frames:  []any{firstSample, map[string]any{"type": "speaking", "sample_rate": 22050}, completed},
			wantPCM: firstSample, wantSampleRate: 24000, wantError: ErrUnavailable,
		},
		{
			name:   "incomplete sample at end of stream",
			frames: []any{[]byte{1, 0, 2}, completed}, wantPCM: firstSample,
			wantSampleRate: 24000, wantError: ErrUnavailable,
		},
		{
			name: "empty upstreams", frames: []any{completed}, wantFallback: true, wantError: ErrUnavailable,
		},
		{
			name:   "audio byte limit",
			frames: []any{firstSample, firstSample, completed}, wantPCM: firstSample,
			wantSampleRate: 24000, maxAudio: 2, wantError: ErrUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var httpCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/audio/speech" {
					httpCalls.Add(1)
					w.Header().Set("Content-Type", "audio/pcm")
					w.Header().Set("X-Sample-Rate", "22050")
					_, _ = w.Write(tc.httpBody)
					return
				}
				upgrader := websocket.Upgrader{}
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.WriteJSON(map[string]any{"type": "ready", "sample_rate": 24000, "format": "s16le"})
				_, _, _ = conn.ReadMessage()
				_ = conn.WriteJSON(map[string]string{"type": "started"})
				_, _, _ = conn.ReadMessage()
				for _, frame := range tc.frames {
					if pcm, ok := frame.([]byte); ok {
						_ = conn.WriteMessage(websocket.BinaryMessage, pcm)
					} else {
						_ = conn.WriteJSON(frame)
					}
				}
			}))
			t.Cleanup(server.Close)
			ch := breezeChannel(server.URL, server.URL+"/websocket")
			ch.Voice.RequestTimeout = 2 * time.Second
			ch.Voice.MaxAudioBytes = tc.maxAudio
			client := New(ch)
			var got []byte
			_, err := client.StreamPlayback(t.Context(), "", "audio", func(sampleRate int, pcm []byte, wait bool) error {
				if wait != tc.wantFallback {
					t.Fatalf("wait for completion = %t, expected HTTP fallback = %t", wait, tc.wantFallback)
				}
				if sampleRate != tc.wantSampleRate || len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > pcmChunk {
					t.Fatalf("sample rate = %d, frame length = %d", sampleRate, len(pcm))
				}
				got = append(got, pcm...)
				return tc.emitError
			})
			var wantHTTPCalls int32
			if tc.wantFallback {
				wantHTTPCalls = 1
			}
			if !errors.Is(err, tc.wantError) || !bytes.Equal(got, tc.wantPCM) || httpCalls.Load() != wantHTTPCalls {
				t.Fatalf("PCM length = %d, HTTP calls = %d, error = %v", len(got), httpCalls.Load(), err)
			}
		})
	}
}

func TestStreamPCMDeadlineDoesNotGiveFallbackAnotherBudget(t *testing.T) {
	var httpCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/speech" {
			httpCalls.Add(1)
			return
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	}))
	t.Cleanup(server.Close)
	ch := breezeChannel(server.URL, server.URL+"/websocket")
	ch.Voice.RequestTimeout = 150 * time.Millisecond
	client := New(ch)
	if _, err := client.StreamPCM(t.Context(), "", "audio", nil); !errors.Is(err, context.DeadlineExceeded) || httpCalls.Load() != 0 {
		t.Fatalf("error = %v, HTTP calls = %d", err, httpCalls.Load())
	}
}

func TestWebSocketDiscoveryDoesNotBlockOtherRequests(t *testing.T) {
	var calls atomic.Int32
	firstRequest := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(firstRequest)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write([]byte(`{"status":"ok","ws_port":8137}`))
	}))
	t.Cleanup(server.Close)
	defer func() {
		close(release)
		<-finished
	}()
	client := testClient(server.URL)
	go func() {
		defer close(finished)
		_, _ = client.websocketURL(t.Context())
	}()
	select {
	case <-firstRequest:
	case <-time.After(time.Second):
		t.Fatal("first discovery request did not reach the service")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if address, err := client.websocketURL(ctx); err != nil || address == "" || calls.Load() != 2 {
		t.Fatalf("WebSocket address = %q, error = %v, health calls = %d", address, err, calls.Load())
	}
}

func TestFailedWebSocketDialDiscardsDiscoveredAddress(t *testing.T) {
	var healthCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		healthCalls.Add(1)
		_, port, err := net.SplitHostPort(r.Host)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintf(w, `{"status":"ok","ws_port":%s}`, port)
	}))
	t.Cleanup(server.Close)
	cfg := breezeChannel(server.URL, "")
	cfg.Discovery = cache.New[string, string](cache.Policy{TTL: time.Minute, Size: 2})
	t.Cleanup(cfg.Discovery.Close)
	client := New(cfg)
	ctx := t.Context()
	for range 2 {
		if _, err := client.websocketURL(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls := healthCalls.Load(); calls != 1 {
		t.Fatalf("warm discovery made %d health requests", calls)
	}
	if _, err := client.synthesizeRealtime(ctx, "clara", "text", Options{}, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("failed dial returned %v", err)
	}
	if _, err := client.websocketURL(ctx); err != nil || healthCalls.Load() != 2 {
		t.Fatalf("refresh after failed dial made %d health requests, error %v", healthCalls.Load(), err)
	}
}

func TestCacheRevisionUsesEffectiveVoice(t *testing.T) {
	cfg := breezeChannel("http://127.0.0.1", "")
	cfg.Voice.Voices = []audio.Voice{{Alias: "default", ID: "voice_a"}, {Alias: "warm", ID: "voice_a"}, {Alias: "other", ID: "voice_b"}}
	cfg.Voice.DefaultVoice = "default"
	client := New(cfg)
	revision := client.CacheRevision("")
	if revision == "" || revision != client.CacheRevision("default") || revision != client.CacheRevision(" warm ") || revision != New(cfg).CacheRevision("") {
		t.Fatal("the same effective voice must have a stable revision in one process")
	}
	if other := client.CacheRevision("other"); other == "" || other == revision {
		t.Fatal("another voice must have a different revision")
	}
	configChanged := cfg
	configChanged.Voice.Instruction = "Read more slowly."
	if got := New(configChanged).CacheRevision(""); got == "" || got == revision {
		t.Fatal("a different instruction must invalidate cached audio")
	}
	configChanged = cfg
	configChanged.Voice.CFGScale = 1.5
	if got := New(configChanged).CacheRevision(""); got == "" || got == revision {
		t.Fatal("a different guidance scale must invalidate cached audio")
	}
	configChanged = cfg
	configChanged.ID = "other-channel"
	if got := New(configChanged).CacheRevision(""); got == "" || got == revision {
		t.Fatal("another channel using the same voice must invalidate cached audio")
	}
	configChanged = cfg
	configChanged.Revision++
	if got := New(configChanged).CacheRevision(""); got == "" || got == revision {
		t.Fatal("an updated channel must invalidate cached audio")
	}
	if client.CacheRevision("unknown") != "" || New(Config{}).CacheRevision("") != "" || (*Client)(nil).CacheRevision("") != "" {
		t.Fatal("an unknown voice or disabled client must have no revision")
	}
}
