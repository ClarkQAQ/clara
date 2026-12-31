package coding

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	acp "github.com/coder/acp-go-sdk"
)

func imageFixture(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestACPReadQueuedAttachmentChunks(t *testing.T) {
	h := Host{}
	h.Config.Home = t.TempDir()
	data := append(imageFixture(t), make([]byte, 4<<20)...)
	file, err := session.SaveAttachment(h.Config.Home, session.Attachment{Filename: "queued.png", MediaType: "image/png"}, data)
	if err != nil {
		t.Fatal(err)
	}
	turn := &session.Turn{Cells: []session.Cell{{Kind: "attachments", Attachments: []session.Attachment{file}}}}
	req := appwire.Request{Attachments: []appwire.Attachment{{Hash: file.Hash}}}
	legacy, err := h.acpReadImage(req, nil)
	if err != nil || legacy.Next != 256<<10 {
		t.Fatalf("legacy chunk: %d, %v", legacy.Next, err)
	}
	for _, next := range []int{4 << 20, -1} {
		chunk, err := h.acpReadImage(req, turn)
		if err != nil || chunk.MediaType != file.MediaType || chunk.Next != next {
			t.Fatalf("chunk at %d: %q, %d, %v", req.Offset, chunk.MediaType, chunk.Next, err)
		}
		b, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil || !bytes.Equal(b, data[req.Offset:min(req.Offset+(4<<20), len(data))]) {
			t.Fatalf("unexpected chunk content at %d", req.Offset)
		}
		req.Offset = next
	}
	if _, err := h.acpReadImage(req, turn); err == nil {
		t.Fatal("negative offset accepted")
	}
}

func TestACPReadHistoricalImageWithLowerInputLimit(t *testing.T) {
	h := Host{}
	h.Config.Home = t.TempDir()
	h.Config.Images.MaxSourceBytes = 1
	data := append(imageFixture(t), make([]byte, 16<<20)...)
	item, err := session.SaveAttachment(h.Config.Home, session.Attachment{Filename: "large.png", MediaType: "image/png"}, data)
	if err != nil {
		t.Fatal(err)
	}
	turn := &session.Turn{Attachments: []session.Attachment{item}}
	req := appwire.Request{Kind: "thumbnail", Attachments: []appwire.Attachment{{Hash: item.Hash}}}
	thumbnail, err := h.acpReadImage(req, turn)
	if err != nil || thumbnail.Next != -1 || thumbnail.MediaType != "image/png" || thumbnail.Data == "" {
		t.Fatal("failed to read saved image thumbnail", err)
	}
}

func TestACPMixedImageSources(t *testing.T) {
	c, h := testHost(t, t.TempDir(), DemoModel{})
	entry := acpConversation{chat: c}
	png := imageFixture(t)
	saved, err := AttachBytes(t.Context(), h.Config.Home, "pasted.png", png, h.Config.Images)
	if err != nil {
		t.Fatal(err)
	}
	link := acp.ResourceLinkBlock(saved.Filename, "clara-attachment:"+saved.Hash)
	link.ResourceLink.Meta = map[string]any{appwire.Namespace + "attachment": true}
	link.ResourceLink.MimeType = &saved.MediaType
	inline := acp.ImageBlock(base64.StdEncoding.EncodeToString(png), "image/png")
	req := acp.PromptRequest{
		Meta:   map[string]any{appwire.ImageFilenames: []any{"uploaded.png"}},
		Prompt: []acp.ContentBlock{link, acp.TextBlock("and"), inline},
	}
	prepare := func(extended bool) ([]model.Message, error) {
		return entry.preparePrompt(t.Context(), req, []model.Message{{Content: []model.MessagePart{
			model.TextPart{Text: "resource"}, model.TextPart{Text: "and"}, model.FilePart{Data: png, MediaType: "image/png"},
		}}}, extended)
	}
	c.Host.Config.Images.MaxAttachments = 1
	got, err := prepare(false)
	if err != nil || got[0].Content[0].(model.TextPart).Text != "resource" || got[0].Content[2].(model.FilePart).Filename == "uploaded.png" {
		t.Fatal("standard input used Clara extension metadata", err)
	}
	if _, err := prepare(true); err == nil {
		t.Fatal("mixed image count was not checked")
	}
	c.Host.Config.Images.MaxAttachments = 2
	got, err = prepare(true)
	if err != nil {
		t.Fatal(err)
	}
	parts := got[0].Content
	if parts[0].(model.FilePart).Filename != saved.Filename || parts[1].(model.TextPart).Text != "and" || parts[2].(model.FilePart).Filename != "uploaded.png" {
		t.Fatal("mixed image prompt lost names or changed order")
	}
}

func TestImageAttachmentRecoveryForkAndTextModelProjection(t *testing.T) {
	data := imageFixture(t)
	var calls atomic.Int32
	c, h := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		calls.Add(1)
		return demoText("Screenshot shows a red pixel."), nil
	}})
	a, err := AttachBytes(t.Context(), h.Config.Home, "shot.png", data, setting.Images{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := attachmentFiles(t.Context(), h.Config.Home, []session.Attachment{a}, setting.Images{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := c.StartWithAttachments(t.Context(), prompt.Execute, "Inspect this image.", []session.Attachment{a})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	turn, err := c.Store.ReadTurn(0)
	if err != nil || len(turn.Attachments) != 1 || turn.Attachments[0].Width != 8 || turn.Attachments[0].Height != 6 {
		t.Fatal("image transcript missing", turn.Attachments, err)
	}
	db := sessionFixtureDB(t, h.Config.Home)
	var raw []byte
	if err := db.QueryRowContext(t.Context(), "SELECT checkpoint FROM sessions WHERE id = ?", c.Session.ID()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("clara-blob:")) || bytes.Contains(raw, []byte("iVBOR")) {
		t.Fatal("image data was inlined into the checkpoint")
	}
	history := c.Session.Messages()
	projected := withoutImages(history)
	if !strings.Contains(session.Text(projected[0]), omittedImage) {
		t.Fatal("text model did not receive omission explanation")
	}
	found := false
	for _, part := range history[0].Content {
		if file, ok := model.AsMessagePart[model.FilePart](part); ok {
			found = bytes.Equal(file.Data, files[0].Data)
		}
	}
	if !found {
		t.Fatal("request projection destroyed image history")
	}
	branchStore, err := c.Store.Fork(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer branchStore.Close()
	if branchStore.TurnCount() != 0 {
		t.Fatal("rewind retained selected turn")
	}
	id := c.Session.ID()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(h.Config.Home, id, c.Workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := h.Open(t.Context(), c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !bytes.Equal(restored.Session.Messages()[0].Content[1].(model.FilePart).Data, files[0].Data) {
		t.Fatal("image did not survive recovery")
	}
	finish(t, restored, prompt.Execute, "Continue with these findings.")
	if err := restored.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(session.Text(restored.Session.Messages()[0]), "iVBOR") {
		t.Fatal("base64 entered compaction text")
	}
	if _, err := a.File(h.Config.Home); err != nil {
		t.Fatal("compaction lost original image", err)
	}
	if err := os.WriteFile(filepath.Join(h.Config.Home, "attachments", a.Hash), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.File(h.Config.Home); err == nil {
		t.Fatal("corrupt attachment accepted")
	}
}
func TestImagePathsLimitsAndUnsupportedNewInput(t *testing.T) {
	root := t.TempDir()
	imagePath := filepath.Join(root, "one shot.png")
	if err := os.WriteFile(imagePath, imageFixture(t), 0600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{imagePath, fmt.Sprintf("%q", imagePath), strings.ReplaceAll(imagePath, " ", `\ `), "file://" + strings.ReplaceAll(imagePath, " ", "%20")} {
		paths, ok, err := ImagePaths(raw)
		if err != nil || !ok || len(paths) != 1 {
			t.Fatal("path not recognized", raw, paths, err)
		}
	}
	if _, ok, _ := ImagePaths("please read " + imagePath); ok {
		t.Fatal("ordinary text became an attachment")
	}
	c, h := testHost(t, root, DemoModel{})
	cfg := c.Host.Config
	cfg.Models = map[string]setting.Model{"fixture": {ID: "fixture", InputModalities: []string{"text"}}}
	c.Host.Config = cfg
	a, err := LoadAttachment(t.Context(), h.Config.Home, root, imagePath, setting.Images{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.StartWithAttachments(t.Context(), prompt.Execute, "image", []session.Attachment{a}); err == nil {
		t.Fatal("new unsupported image accepted")
	}
	if _, err := attachmentFiles(t.Context(), h.Config.Home, []session.Attachment{a, a}, setting.Images{MaxAttachments: 1}); err == nil {
		t.Fatal("attachment count ignored")
	}
	if _, err := AttachBytes(t.Context(), h.Config.Home, "bad.png", []byte("not image"), setting.Images{}); err == nil {
		t.Fatal("bad image accepted")
	}
}
func TestImageAttachmentsResizeAndRespectOptionalSubmissionLimits(t *testing.T) {
	home := t.TempDir()
	item, err := AttachBytes(t.Context(), home, "shot.png", imageFixture(t), setting.Images{MaxPixels: 12})
	if err != nil || item.Width != 4 || item.Height != 3 {
		t.Fatalf("pixel limit did not resize the attachment: %+v, %v", item, err)
	}
	attachments := slices.Repeat([]session.Attachment{item}, 5)
	for _, limits := range []setting.Images{{}, {MaxAttachments: -1, MaxTotalBytes: -1}} {
		files, err := attachmentFiles(t.Context(), home, attachments, limits)
		if err != nil || len(files) != len(attachments) {
			t.Fatalf("unlimited submission returned %d files: %v", len(files), err)
		}
	}
	if _, err := attachmentFiles(t.Context(), home, attachments, setting.Images{MaxTotalBytes: item.Size * 4}); err == nil {
		t.Fatal("configured total byte limit was ignored")
	}
}

func TestImageDraftAndSubmissionLimits(t *testing.T) {
	home := t.TempDir()
	item, err := AttachBytes(t.Context(), home, "image.png", imageFixture(t), setting.Images{})
	if err != nil {
		t.Fatal(err)
	}
	unknown := item
	unknown.Size = 0
	items := []session.Attachment{item, unknown}
	for _, tc := range []struct {
		limits  setting.Images
		allowed bool
	}{
		{setting.Images{MaxAttachments: 2, MaxTotalBytes: item.Size * 2}, true},
		{setting.Images{MaxAttachments: 1}, false},
		{setting.Images{MaxTotalBytes: item.Size*2 - 1}, false},
		{setting.Images{MaxAttachments: -1, MaxTotalBytes: -1}, true},
	} {
		if err := CheckDraftImages(home, tc.limits, items[:1], items[1:]); (err == nil) != tc.allowed {
			t.Fatalf("draft with %+v: %v", tc.limits, err)
		}
		if _, err := attachmentFiles(t.Context(), home, items, tc.limits); (err == nil) != tc.allowed {
			t.Fatalf("submission with %+v: %v", tc.limits, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := attachmentFiles(ctx, home, items, setting.Images{}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled submission", err)
	}
}

func TestSavedJPEGReusedUntilDimensionsChange(t *testing.T) {
	home := t.TempDir()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 48, 32)), &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	item, err := session.SaveAttachment(home, session.Attachment{Filename: "saved.jpg", MediaType: "image/jpeg"}, encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	items := []session.Attachment{item}
	limits := setting.Images{MaxSourceBytes: int64(item.Size), MaxDimension: 48, MaxPixels: 48 * 32}
	files, err := attachmentFiles(t.Context(), home, items, limits)
	if err != nil || !bytes.Equal(files[0].Data, encoded.Bytes()) {
		t.Fatal("stored JPEG was re-encoded", err)
	}
	limits.MaxSourceBytes--
	if _, err := attachmentFiles(t.Context(), home, items, limits); err == nil {
		t.Fatal("accepted oversized resubmission")
	}
	items[0].Width, items[0].Height = 1, 1
	files, err = attachmentFiles(t.Context(), home, items, setting.Images{MaxDimension: 24})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(files[0].Data))
	if err != nil || cfg.Width != 24 || cfg.Height != 16 {
		t.Fatalf("saved image did not adapt to smaller dimensions: %+v, %v", cfg, err)
	}
	original, err := item.File(home)
	if err != nil || !bytes.Equal(original.Data, encoded.Bytes()) {
		t.Fatal("resubmission changed saved image", err)
	}
}

func BenchmarkImageDraft(b *testing.B) {
	items := slices.Repeat([]session.Attachment{{Size: 256 << 10}}, 10)
	limits := setting.Images{MaxTotalBytes: 10 * items[0].Size}
	b.ReportAllocs()
	for b.Loop() {
		for i := range items {
			if err := CheckDraftImages("", limits, items[:i], items[i:i+1]); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func TestImagesReachBothProtocols(t *testing.T) {
	for _, protocol := range []string{"completions", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			var requests atomic.Int32
			c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var body any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				text := fmt.Sprint(body)
				if !strings.Contains(text, "data:image/png;base64,") {
					t.Error("image did not reach wire", protocol)
				}
				if protocol == "completions" {
					sendTextSSE(w, "Image received.", true)
				} else {
					sendResponseText(w)
				}
			})
			if protocol == "responses" {
				c.Host.Config.Protocol = protocol
				factory, err := c.Host.Config.Factory()
				if err != nil {
					t.Fatal(err)
				}
				c.Host.Models = factory
				if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
					t.Fatal(err)
				}
			}
			item, err := AttachBytes(t.Context(), c.Host.Config.Home, "one.png", imageFixture(t), c.Host.Config.Images)
			if err != nil {
				t.Fatal(err)
			}
			run, err := c.StartWithAttachments(t.Context(), prompt.Execute, "", []session.Attachment{item})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := run.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			if requests.Load() != 1 {
				t.Fatal(requests.Load())
			}
		})
	}
}
func TestProviderRoutingAndModeSpecificEffort(t *testing.T) {
	var requests []string
	c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model, ReasoningEffort string
			Reasoning              struct{ Effort string }
		}
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		json.Unmarshal(raw["model"], &body.Model)
		json.Unmarshal(raw["reasoning_effort"], &body.ReasoningEffort)
		requests = append(requests, body.Model+" "+body.ReasoningEffort)
		sendTextSSE(w, "done", true)
	})
	c.Host.Config.PlanEffort = "high"
	if err := c.Store.SetSelection("", "fixture", "low", "high"); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "agent mode")
	finish(t, c, prompt.Plan, "plan mode")
	if len(requests) != 2 || requests[0] != "fixture low" || requests[1] != "fixture high" {
		t.Fatal("mode-specific efforts not applied", requests)
	}
}
func TestConfiguredToolTimeoutAndShellDefaults(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	slow := model.NewAgentTool("slow", "wait", func(ctx context.Context, _ struct{}, _ model.ToolCall) (model.ToolResponse, error) {
		<-ctx.Done()
		return model.ToolResponse{}, ctx.Err()
	})
	wrapped := configuredTool{AgentTool: slow, timeout: 10 * time.Millisecond, parallel: true}
	if _, err := wrapped.Run(t.Context(), model.ToolCall{Input: `{}`}); err == nil {
		t.Fatal("tool timeout did not execute")
	}
	var input string
	capture := model.NewAgentTool("shell", "capture", func(_ context.Context, args map[string]any, _ model.ToolCall) (model.ToolResponse, error) {
		bytes, _ := json.Marshal(args)
		input = string(bytes)
		return model.NewTextResponse("ok"), nil
	})
	c.Host.Config.Tools.Shell = setting.Shell{TimeoutSeconds: new(10)}
	c.Host.Config.Tools.DefaultTimeoutSeconds = 20
	c.Host.Config.Tools.Timeouts = map[string]int{"exec_command": 5}
	tools := c.configureTools([]model.AgentTool{capture}, setting.Model{})
	if deadline := tools[0].Info().Timeout; deadline != 20*time.Second {
		t.Fatalf("unexpected default shell deadline: %v", deadline)
	}
	c.Host.Config.Tools.Shell.TimeoutSeconds = new(90000)
	if deadline := c.configureTools([]model.AgentTool{capture}, setting.Model{})[0].Info().Timeout; deadline != 20*time.Second {
		t.Fatalf("obsolete shell override changed the deadline: %v", deadline)
	}
	c.Host.Config.Tools.Shell.TimeoutSeconds = new(10)
	c.Host.Config.Tools.Timeouts["shell"] = 15
	tools = c.configureTools([]model.AgentTool{capture}, setting.Model{})
	if deadline := tools[0].Info().Timeout; deadline != 20*time.Second {
		t.Fatalf("unexpected named shell deadline: %v", deadline)
	}
	for _, tc := range []struct{ input, expected string }{
		{`{"command":"test"}`, `{"command":"test"}`},
		{`{"command":"test","timeout":1.25}`, `{"command":"test","timeout":1.25}`},
	} {
		if _, err := tools[0].Run(t.Context(), model.ToolCall{Input: tc.input}); err != nil {
			t.Fatal(err)
		}
		if input != tc.expected {
			t.Fatalf("got %s, want %s", input, tc.expected)
		}
	}
}

func TestSameModelAcrossProvidersAndRequestCapabilities(t *testing.T) {
	var seen [2]atomic.Int32
	providers := map[string]setting.Provider{}
	for i, name := range []string{"first", "second"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var raw map[string]any
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Error(err)
			}
			if r.Header.Get("Authorization") != "Bearer "+name || raw["model"] != "same-model" {
				t.Error("provider routing/auth mismatch", i)
			}
			if raw["parallel_tool_calls"] != false || raw["max_tokens"] != float64(64) {
				t.Error("capability options absent", raw["parallel_tool_calls"], raw["max_completion_tokens"])
			}
			seen[i].Add(1)
			sendTextSSE(w, "done", true)
		}))
		t.Cleanup(server.Close)
		providers[name] = setting.Provider{BaseURL: server.URL + "/v1", WireAPI: "completions", APIKey: name, Models: map[string]setting.Model{"same": {ID: "same-model", MaxOutputTokens: 64, SupportsParallelToolCalls: new(false), SupportedReasoningLevels: []model.ReasoningEffort{"low", "high"}, DefaultReasoningLevel: "low"}}}
	}
	root := t.TempDir()
	workspace, err := ResolveWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := (setting.Config{Home: t.TempDir(), DefaultModel: "same", ModelProvider: "first", Providers: providers}).SelectProvider("first")
	if err != nil {
		t.Fatal(err)
	}
	h := Host{Config: cfg}
	store := session.New(cfg.Home, session.Meta{Project: workspace.Root, Cwd: workspace.Cwd, Model: "same"})
	c, err := h.Open(t.Context(), workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	finish(t, c, prompt.Execute, "first provider")
	if err := c.ChangeSelection(t.Context(), "second", "same", "high", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "second provider")
	if seen[0].Load() != 1 || seen[1].Load() != 1 || c.Store.Meta().Provider != "second" {
		t.Fatal("same-name selection confused providers", seen[0].Load(), seen[1].Load(), c.Store.Meta())
	}
	if err := c.ChangeSelection(t.Context(), "first", "same", "ultra", prompt.Plan); err == nil {
		t.Fatal("unsupported explicit effort accepted")
	}
}

func TestRetiredShellDefaultsIgnored(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	before := core.CodeModeDefinitions(c.configureTools(c.items, setting.Model{}))
	c.Host.Config.Tools.Shell = setting.Shell{TimeoutSeconds: new(15)}
	after := core.CodeModeDefinitions(c.configureTools(c.items, setting.Model{}))
	if !reflect.DeepEqual(before, after) {
		t.Fatal("host command defaults changed the wire declaration")
	}
	_, result, err := c.Call(prompt.Execute).PrepareStep(t.Context(), core.PrepareStepFunctionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := contextText(result.Messages)
	if strings.Contains(text, "yield_time_ms") || strings.Contains(text, "defaults to 15 seconds") {
		t.Fatal("obsolete command settings leaked into the command workflow")
	}
}

func TestViewAndScriptImagesSurviveRecovery(t *testing.T) {
	cwd := t.TempDir()
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cwd, "one.png", string(imageFixture(t)))
	writeTestFile(t, cwd, "two.png", small.String())
	writeTestFile(t, cwd, "skip.png", small.String())
	const script = `const [a,b] = await Promise.all(["one.png","two.png","skip.png"].map(path => tools.view({path})))
text("Compare B to A")
console.log({a})
image(b)
text("Next is A")
image([b,a])
text("End of comparison")
return [a,b]`
	var last []model.Message
	var step atomic.Int32
	c, h := testHost(t, cwd, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		switch step.Add(1) {
		case 1:
			return toolReply("view", map[string]string{"path": "one.png"}, 1), nil
		case 2:
			return toolReply("codemode", map[string]string{"code": script}, 2), nil
		default:
			last = call.Prompt
			return demoText("done"), nil
		}
	}})
	finish(t, c, prompt.Execute, "Compare both images.")
	check := func(messages []model.Message) {
		t.Helper()
		var widths []int
		for _, msg := range messages {
			for _, part := range msg.Content {
				result, ok := model.AsMessagePart[model.ToolResultPart](part)
				if !ok {
					continue
				}
				media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output)
				if !ok {
					t.Fatalf("expected image from %s: %v", result.ToolCallID, result.Output)
				}
				if strings.Contains(media.Text, "iVBOR") || strings.Count(media.Text, "8x6") != 1 {
					t.Fatalf("unexpected caption from %s: %q", result.ToolCallID, media.Text)
				}
				if len(media.AdditionalImages) > 0 {
					first, second := strings.Index(media.Text, "two.png"), strings.Index(media.Text, "one.png")
					if first < 0 || second <= first || strings.Contains(media.Text, "skip.png") || !strings.Contains(media.Text, "Compare B to A") {
						t.Fatalf("captions must follow the selected images: %q", media.Text)
					}
					segments := media.TextSegments()
					if !strings.Contains(segments[0], "Compare B to A") || !strings.Contains(segments[0], "two.png") ||
						!strings.Contains(segments[1], "Next is A") || !strings.Contains(segments[1], "one.png") ||
						!strings.Contains(segments[2], "End of comparison") {
						t.Fatalf("lost script image positions: %q", segments)
					}
				}
				for _, pic := range media.Parts() {
					cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(pic.Data)))
					if err != nil {
						t.Fatal(err)
					}
					widths = append(widths, cfg.Width)
				}
			}
		}
		if !slices.Equal(widths, []int{8, 3, 8}) {
			t.Fatalf("direct and script image widths %v", widths)
		}
	}
	check(last)
	plain := withoutImages(last)
	encoded, err := json.Marshal(plain)
	if err != nil || session.MediaBytes(plain) != 0 || bytes.Count(encoded, []byte(omittedImage)) != 3 || bytes.Contains(encoded, []byte("iVBOR")) {
		t.Fatal("text projection retained images or missed omission notices")
	}
	segments := strings.Split(string(encoded), omittedImage)
	if !strings.Contains(segments[1], "Compare B to A") || !strings.Contains(segments[2], "Next is A") || !strings.Contains(segments[3], "End of comparison") {
		t.Fatal("text model omission notices no longer match the captions")
	}
	check(last)
	db := sessionFixtureDB(t, h.Config.Home)
	var raw []byte
	if err := db.QueryRowContext(t.Context(), "SELECT checkpoint FROM sessions WHERE id = ?", c.Session.ID()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Count(raw, []byte("clara-blob:")) < 3 || bytes.Contains(raw, []byte("iVBOR")) {
		t.Fatal("checkpoint did not store all images as blobs")
	}
	id := c.Session.ID()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(h.Config.Home, id, c.Workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := h.Open(t.Context(), c.Workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	check(restored.Session.Messages())
}
