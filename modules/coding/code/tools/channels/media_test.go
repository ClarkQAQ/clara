package channels

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/model"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
)

func TestMediaChannelsUseLocalConfigAndAuth(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-key" {
			t.Error("missing credential from auth.json")
		}
		switch r.URL.Path {
		case "/v1/tools/tts":
			var in struct {
				Voice string `json:"voice_id"`
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Voice != "stella" {
				t.Errorf("wrong voice: %q", in.Voice)
			}
			w.Header().Set("Content-Type", "audio/pcm")
			_, _ = w.Write([]byte{1, 0, 2, 0})
		case "/v1/tools/asr":
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, `{"request_id":"test","text":"transcribed","duration_ms":1001}`)
		case "/v1/tools/ocr":
			if r.FormValue("purpose") != ocr.Layout {
				t.Error("wrong OCR purpose")
			}
			io.WriteString(w, `{"object":"ocr.result","page_count":1,"pages":[{"index":0,"text":"recognized","finish_reason":"stop"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	}))
	defer upstream.Close()
	write := func(dir, name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf(`{"provider":"deepseek","endpoint":%q}`, upstream.URL)
	write(home, "tools.json", []byte(fmt.Sprintf(`{"channels":{"speech":%s,"asr":%s,"document":%s}}`, config, config, config)))
	write(home, "auth.json", []byte(`{"channels":{"speech":{"api_key":"local-key"},"asr":{"api_key":"local-key"},"document":{"api_key":"local-key"}}}`))
	cfg, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: project, Root: project, SkipCloud: true})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := New(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := host.New(project)
	if err != nil {
		t.Fatal(err)
	}
	tools := catalog.Tools(workspace, true)
	pcm, err := audio.EncodeWAV(make([]byte, 32032), 16000)
	if err != nil {
		t.Fatal(err)
	}
	write(project, "audio.wav", pcm)
	write(project, "doc.pdf", []byte("%PDF-1.4"))
	for _, test := range []struct{ name, input, want string }{
		{media.SpeechName, `{"text":"hello"}`, ".wav"},
		{media.ASRName, `{"path":"audio.wav"}`, "transcribed"},
		{ocr.ToolName, `{"path":"doc.pdf","purpose":"rich_layout_recognition"}`, "recognized"},
	} {
		item := find(tools, test.name)
		if item == nil {
			t.Fatalf("missing tool %s", test.name)
		}
		out, err := item.Run(t.Context(), model.ToolCall{Input: test.input})
		if err != nil || out.IsError || !strings.Contains(out.Content, test.want) {
			t.Errorf("%s: %+v, %v", test.name, out, err)
		}
	}
}
