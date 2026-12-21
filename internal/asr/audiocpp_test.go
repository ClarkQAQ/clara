package asr

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/thesyncim/gopus/container/ogg"

	"clara/internal/speech"
	"clara/internal/toolchannel"
)

func TestAudioCPPFileTranscription(t *testing.T) {
	wav := wavFixture(t, LiveRate, 1, LiveRate+1)
	for _, tc := range []struct {
		name, catalog, response string
		stream                  bool
		want                    Result
		fail                    bool
	}{
		{"streaming", `{"id":"one","task":"asr","mode":"streaming","loaded":false}`,
			"data: {\"type\":\"transcript.text.delta\",\"delta\":\"first\"}\n\ndata: {\"type\":\"transcript.text.done\",\"text\":\"first second\"}\n\n",
			true, Result{"first second", 1001}, false},
		{"silence", `{"id":"one","task":"asr","mode":"offline"}`, `{"text":"","timing":{"audio_duration_ms":203.1}}`, false, Result{"", 204}, false},
		{"manual", "", `{"text":"ok"}`, false, Result{"ok", 1001}, false},
		{"truncated", `{"id":"one","task":"asr","mode":"streaming"}`, "data: {\"type\":\"transcript.text.partial\",\"text\":\"draft\"}\n\ndata: [DONE]\n\n", true, Result{}, true},
		{"no transcript", "", `{"timing":{}}`, false, Result{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/prefix/v1/models" {
					if tc.catalog == "" {
						http.NotFound(w, r)
						return
					}
					io.WriteString(w, `{"data":[`+tc.catalog+`]}`)
					return
				}
				if r.URL.Path != "/prefix/v1/audio/transcriptions" || r.FormValue("model") != "one" || (r.FormValue("stream") == "true") != tc.stream {
					t.Error(r.URL, r.Form)
				}
				file, header, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				defer file.Close()
				data, err := io.ReadAll(file)
				if err != nil || !bytes.Equal(wav, data) || header.Filename != "speech.wav" {
					t.Error("unexpected file")
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				}
				io.WriteString(w, tc.response)
			}))
			defer server.Close()
			c, err := New(t.Context(), toolchannel.Channel{Provider: "audiocpp", Endpoint: server.URL + "/prefix/v1/", Model: "one"})
			if err != nil {
				t.Fatal(err)
			}
			result, err := c.Recognize(t.Context(), Audio{"speech.wav", wav, 2})
			if result != tc.want || tc.fail != errors.Is(err, ErrUnavailable) || !tc.fail && err != nil {
				t.Fatalf("got %+v %v", result, err)
			}
		})
	}
}

func TestAudioCPPSegments(t *testing.T) {
	if PCMBytes(9, math.MaxInt, LiveRate) != 8 || PCMBytes(32002, 1, LiveRate) != 32000 {
		t.Fatal("PCM batches must use the smaller limit and whole samples")
	}
	for _, tc := range []struct {
		name        string
		input       []byte
		want, batch int
	}{
		{"long", wavFixture(t, LiveRate, 1, LiveRate*121), LiveRate * 121, LiveRate * 600},
		{"stereo", wavFixture(t, 44100, 2, 44101), LiveRate + 1, LiveRate / 2},
		{"opus", opusFixture(t, 1, 960), (960 - ogg.DefaultPreSkip) / 3, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			total := 0
			err := Segments(t.Context(), "audiocpp", tc.input, 44+tc.batch*2, 600, func(a Audio, offset int64) error {
				want := min(tc.want-total, tc.batch)
				wav, err := speech.DecodeWAV(a.data)
				if err != nil || a.name != "speech.wav" || wav.SampleRate != LiveRate || len(wav.PCM) != want*2 || offset != int64(total)*1000/LiveRate {
					t.Fatalf("segment at %d ms: rate=%d bytes=%d err=%v", offset, wav.SampleRate, len(wav.PCM), err)
				}
				total += want
				return nil
			})
			if err != nil || total != tc.want {
				t.Fatalf("converted %d/%d frames, %v", total, tc.want, err)
			}
		})
	}
}
