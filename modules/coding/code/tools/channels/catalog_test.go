package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/devices/code"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
)

func login(t *testing.T, home, addr, account string) setting.Config {
	t.Helper()
	raw, err := json.Marshal(deviceagent.Session{Account: account, Instance: addr, Token: "private-session-" + account, Device: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cloud.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := (setting.Config{Home: home, ModelProvider: "local", Providers: map[string]setting.Provider{"local": {}}}).RefreshCloudLogin(t.Context())
	if err != nil || !c.CloudLoggedIn() || c.UsingCloud() {
		t.Fatalf("login with local model failed: %v", err)
	}
	return c
}

func find(items []tool.Tool, name string) tool.Tool {
	for _, item := range items {
		if item.Info().Name == name {
			return item
		}
	}
	return nil
}

func TestLocalPriorityAndCloudMedia(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	fs, err := host.New(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "scan.png"), []byte("image-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	var images, docs, local atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/tools" || r.Header.Get("Authorization") != "Bearer private-session-one" {
			t.Error("unexpected model, connector, or account request")
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(appwire.CloudTools{Image: true, OCRPages: 1, ASR: true, Voices: []string{"primary"}})
			return
		}
		var call appwire.ChannelCall
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil || string(call.File) != "image-bytes" || !bytes.Contains(call.Input, []byte(`"path":"scan.png"`)) || bytes.Contains(call.Input, []byte(project)) {
			t.Errorf("unexpected upload: %s, %v", call.Input, err)
		}
		switch call.Name {
		case media.ImageName:
			images.Add(1)
			_ = json.NewEncoder(w).Encode(appwire.ChannelResult{File: []byte("result")})
		case ocr.ToolName:
			docs.Add(1)
			_ = json.NewEncoder(w).Encode(appwire.ChannelResult{Output: tool.TextResult(`[{"page":1,"text":"first"},{"page":2,"text":"second"}]`)})
		default:
			t.Errorf("unexpected call: %s", call.Name)
		}
	}))
	defer cloud.Close()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		local.Add(1)
		if r.Header.Get("Authorization") != "Bearer local-key" {
			t.Error("wrong local key")
		}
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer endpoint.Close()
	cfg := login(t, home, cloud.URL, "one")
	load := func() *Catalog {
		t.Helper()
		cat, err := New(t.Context(), cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cat
	}
	disabled := false
	cfg.Tools.Channels = map[string]setting.Channel{"image": {Enabled: &disabled}}
	if find(load().Tools(fs, true), media.ImageName) != nil {
		t.Fatal("disabled image provider fell back to Cloud")
	}
	cfg.Tools.Channels["image"] = setting.Channel{Provider: "sdcpp", Endpoint: endpoint.URL, APIKey: "local-key"}
	call := model.ToolCall{Input: `{"prompt":"a tree","path":"scan.png"}`}
	_, err = find(load().Tools(fs, true), media.ImageName).Run(t.Context(), call)
	if err == nil || local.Load() != 1 || images.Load() != 0 {
		t.Fatalf("local failure did not stop routing: %v", err)
	}
	delete(cfg.Tools.Channels, "image")
	catalog := load()
	items := catalog.Tools(fs, true)
	if find(items, media.ASRName) == nil || find(items, media.SpeechName) == nil || find(catalog.Tools(fs, false), media.SpeechName) != nil {
		t.Fatal("wrong audio catalog")
	}
	image := find(items, media.ImageName)
	result, err := image.Run(t.Context(), call)
	if err != nil || !strings.HasPrefix(result.Content, filepath.Join(home, "outputs")) {
		t.Fatalf("unsaved image: %v, %s", err, result.Content)
	}
	if data, err := os.ReadFile(result.Content); err != nil || string(data) != "result" {
		t.Fatalf("wrong image: %v", err)
	}
	ocrTool := find(items, ocr.ToolName)
	for input, want := range map[string]string{`{"path":"scan.png"}`: `"next_page":2`, `{"path":"scan.png","start_page":2}`: "second"} {
		out, err := ocrTool.Run(t.Context(), model.ToolCall{Input: input})
		if err != nil || !strings.Contains(out.Content, want) {
			t.Fatalf("OCR: %+v, %v", out, err)
		}
	}
	if docs.Load() != 1 {
		t.Fatalf("replayed OCR %d times", docs.Load())
	}
	raw, err := os.ReadFile(filepath.Join(home, "cloud", "tools-store.json"))
	if err != nil || bytes.Contains(raw, []byte("private-session")) || bytes.Contains(raw, []byte("local-key")) {
		t.Fatal("unsafe or missing tool catalog")
	}
	cloud.Close()
	if !cfg.CloudTools(t.Context()).Image {
		t.Fatal("unavailable service lost its cached catalog")
	}
	next := login(t, home, cloud.URL, "two")
	if _, err := image.Run(t.Context(), call); err == nil || images.Load() != 1 {
		t.Fatal("old session used after account change")
	}
	if next.CloudTools(t.Context()).Image {
		t.Fatal("old catalog exposed to new account")
	}
	endpoint.Close()
	next = login(t, home, endpoint.URL, "one")
	if next.CloudTools(t.Context()).Image {
		t.Fatal("old catalog exposed to new instance")
	}
}

func TestMCPAndSearchLocalPriority(t *testing.T) {
	var requests atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			var catalog appwire.CloudTools
			for _, server := range []string{"docs", "acp", "maps", "weather", ""} {
				name := "clara__web__search"
				if server != "" {
					name = "mcp__" + server + "__list_resources"
				}
				info := model.ToolInfo{Name: name, Description: "fixture", InputSchema: map[string]any{"type": "object"}, Effect: tool.EffectRead}
				catalog.Tools = append(catalog.Tools, appwire.CloudTool{Info: info, OutputSchema: tool.TextSchema(), Binding: server + "-pin", Server: server})
			}
			_ = json.NewEncoder(w).Encode(catalog)
			return
		}
		requests.Add(1)
		var in appwire.ChannelCall
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Binding != "maps-pin" || in.Name != "mcp__maps__list_resources" {
			t.Error("wrong service or binding")
		}
		_ = json.NewEncoder(w).Encode(appwire.ChannelResult{Output: tool.TextResult("map result")})
	}))
	defer cloud.Close()
	cfg := login(t, t.TempDir(), cloud.URL, "one")
	off := false
	cfg.Tools.WebSearch.Enabled = &off
	cfg.MCP = map[string]setting.MCP{"docs": {Enabled: &off}}
	cat, err := New(t.Context(), cfg, []string{"acp"})
	if err != nil {
		t.Fatal(err)
	}
	if find(cat.Tools(nil, true), "clara__web__search") != nil {
		t.Fatal("disabled search enabled through Cloud")
	}
	services := cat.MCP(nil)
	if len(services) != 2 {
		t.Fatalf("wrong MCP servers: %v", services)
	}
	item := find(services, "mcp__maps__list_resources")
	if item == nil || find(services, "mcp__weather__list_resources") == nil {
		t.Fatal("missing independent Cloud MCP tools")
	}
	result, err := item.Run(t.Context(), model.ToolCall{Input: "{}"})
	if err != nil || result.Content != "map result" || requests.Load() != 1 {
		t.Fatalf("unexpected MCP result: %+v, %v", result, err)
	}
	// Distinct service names may normalize to the same script namespace.
	local := cat.bind(appwire.CloudTool{Info: item.Info(), OutputSchema: tool.TextSchema()}, "mcp__maps__list_resources")
	merged := cat.MCP([]tool.Tool{local})
	if len(merged) != 3 || merged[0] != local || !strings.HasPrefix(merged[1].Info().Name, "mcp__maps_") || merged[1].Info().Name == local.Info().Name || merged[2].Info().Name != "mcp__weather__list_resources" {
		t.Fatalf("merged MCP catalog lost a service: %v", merged)
	}
	result, err = merged[1].Run(t.Context(), model.ToolCall{Name: merged[1].Info().Name, Input: "{}"})
	if err != nil || result.Content != "map result" || requests.Load() != 2 {
		t.Fatalf("renamed MCP binding: %+v, %v", result, err)
	}
	cfg.Tools.WebSearch = setting.WebSearch{}
	cat, err = New(t.Context(), cfg, nil)
	if err != nil || find(cat.Tools(nil, true), "clara__web__search") == nil {
		t.Fatal("unconfigured search did not use Cloud")
	}
}

func TestChannelTimeoutPrecedence(t *testing.T) {
	cat := &Catalog{config: setting.Config{Tools: setting.Tools{
		DefaultTimeoutSeconds: 90000,
		Timeouts:              map[string]int{media.ASRName: 90001},
		Channels: map[string]setting.Channel{
			"asr": {}, "image": {}, "document": {RequestTimeoutSeconds: 90002},
			"speech": {RequestTimeoutSeconds: 90003, ProbeTimeoutSeconds: 20, HandshakeTimeoutSeconds: 45},
		},
	}}, cloud: appwire.CloudTools{Image: true, ASR: true, Voices: []string{"voice"}, OCRPages: 1,
		ImageTimeout: 2 * time.Hour, ASRTimeout: 3 * time.Hour, SpeechTimeout: 4 * time.Hour, OCRTimeout: 5 * time.Hour}}
	items := cat.Tools(nil, true)
	for name, seconds := range map[string]int{
		media.ImageName: 90000, media.ASRName: 90000, ocr.ToolName: 90002, media.SpeechName: 90003,
	} {
		if got := find(items, name).Info().Timeout; got != time.Duration(seconds)*time.Second {
			t.Errorf("local %s: %s", name, got)
		}
	}
	ch := cat.config.Tools.Channels["speech"]
	speech := speechConfig(&ch, find(items, media.SpeechName).Info().Timeout)
	if speech.Voice.RequestTimeout != 90003*time.Second {
		t.Fatal("speech timeout settings not applied")
	}
	if asr := asrConfig(&setting.Channel{}, find(items, media.ASRName).Info().Timeout); asr.Timeout != 90000*time.Second {
		t.Fatal("ASR timeout lost")
	}
	cat.config.Tools.Channels = nil
	items = cat.Tools(nil, true)
	for name, want := range map[string]time.Duration{
		media.ImageName: 2 * time.Hour, media.ASRName: 3 * time.Hour, media.SpeechName: 4 * time.Hour, ocr.ToolName: 5 * time.Hour,
	} {
		if got := find(items, name).Info().Timeout; got != want {
			t.Errorf("cloud %s: %s", name, got)
		}
	}
	remote := appwire.CloudTool{Info: model.ToolInfo{Name: "mcp__one__remote", Timeout: 26 * time.Hour}}
	if got := cat.bind(remote, "mcp__alias").Info().Timeout; got != 26*time.Hour {
		t.Fatalf("remote timeout lost: %s", got)
	}
}

func TestCloudToolUsesCurrentTimeout(t *testing.T) {
	const name = "mcp__maps__route"
	var timeout atomic.Int64
	var posts atomic.Int32
	timeout.Store(int64(10 * time.Millisecond))
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			entry := appwire.CloudTool{Info: model.ToolInfo{Name: name, Timeout: time.Duration(timeout.Load()), InputSchema: map[string]any{"type": "object"}, Effect: tool.EffectRead}, OutputSchema: tool.TextSchema(), Server: "maps", Binding: "one"}
			_ = json.NewEncoder(w).Encode(appwire.CloudTools{Tools: []appwire.CloudTool{entry}})
			return
		}
		if r.Header.Get(appwire.ToolNameHeader) != name || r.Header.Get(appwire.ToolBindingHeader) != "one" {
			t.Error("missing early routing metadata")
		}
		posts.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(80 * time.Millisecond):
			_ = json.NewEncoder(w).Encode(appwire.ChannelResult{Output: tool.TextResult("done")})
		}
	}))
	defer cloud.Close()
	catalog, err := New(t.Context(), login(t, t.TempDir(), cloud.URL, "one"), nil)
	if err != nil {
		t.Fatal(err)
	}
	item := find(catalog.MCP(nil), name)
	if item == nil || !item.Info().ManagesTimeout {
		t.Fatal("cached timeout still enforced by dispatcher")
	}
	call := model.ToolCall{Name: name, Input: "{}"}
	for _, wait := range []time.Duration{time.Second, 20 * time.Millisecond, time.Second} {
		timeout.Store(int64(wait))
		output, err := item.Run(t.Context(), call)
		if wait == time.Second {
			if err != nil || output.Content != "done" {
				t.Fatal(output, err)
			}
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("current deadline not applied: %v", err)
		}
	}
	before := posts.Load()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := item.Run(ctx, call); !errors.Is(err, context.Canceled) || posts.Load() != before || before > 3 {
		t.Fatal("unexpected tool replay", posts.Load(), err)
	}
}
