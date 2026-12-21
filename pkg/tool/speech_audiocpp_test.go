package tool

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"clara/pkg/tool/audio"
	"clara/pkg/tool/audiocpp"
)

func TestAudioCPPProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"speaker","task":"tts","family":"voxcpm2","mode":"streaming"}]}`)
			return
		}
		var body struct {
			Voice   *string
			Input   string
			Options map[string]bool
			Stream  string `json:"stream_format"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		retry, ok := body.Options["retry_badcase"]
		if err != nil || r.URL.Path != "/v1/audio/speech" || body.Voice != nil || body.Input != "hello" || !ok || retry {
			t.Errorf("unexpected request %+v: %v", body, err)
		}
		if body.Stream == "" {
			wav, err := PCM16WAV([]byte{1, 0, 2, 0}, 44100, 1)
			if err != nil {
				t.Error(err)
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"type":"speech.audio.delta","audio":"AQA="}

data: {"type":"speech.audio.delta","audio":"AgA="}

data: {"type":"speech.audio.done"}

`)
	}))
	defer server.Close()
	for _, format := range []audiocpp.Format{{}, {SampleRate: 44100, Channels: 1}} {
		provider, err := NewAudioCPP(AudioCPPConfig{BaseURL: server.URL, Model: "speaker", Format: format})
		if err != nil || !slices.Equal(provider.Voices(), []string{"default"}) {
			t.Fatal(err)
		}
		if _, err := provider.Synthesize(t.Context(), SpeechRequest{Voice: "unknown"}); err == nil {
			t.Fatal("accepted unknown voice")
		}
		file, err := provider.Synthesize(t.Context(), SpeechRequest{Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		wav, err := audio.InspectWAV(file.Data)
		if err != nil || file.MIME != "audio/wav" || wav.SampleRate != 44100 || wav.Channels != 1 || !bytes.Equal(wav.PCM, []byte{1, 0, 2, 0}) {
			t.Fatalf("%+v %v", file, err)
		}
	}
}
