package view_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestInlineToolImageProjection(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewNRGBA(image.Rect(0, 0, 16, 8))); err != nil {
		t.Fatal(err)
	}
	const caption = "comparison complete"
	picture := model.ToolImage{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(pngData.Bytes())}
	media := model.ToolResultOutputContentMedia{Text: caption, MediaType: picture.MediaType, Data: picture.Data, AdditionalImages: []model.ToolImage{picture}}
	history := []model.Message{{Role: model.MessageRoleTool, Content: []model.MessagePart{
		model.ToolResultPart{ToolCallID: "script", Output: media, ClientMetadata: `{"script_resumed":true}`},
	}}}
	original := agenttest.PromptHistoryJSON(t, history)
	limits := imagelimits.ForModel(&agenttest.InputImageCapture{Modalities: []string{"text", "image"}})
	project := func(t *testing.T, limits imagelimits.Limits, wantImages bool) model.ToolResultOutputContent {
		t.Helper()
		v := &viewtools.Session{Limits: limits}
		projected, viewed := v.Project(t.Context(), prompting.Request{}, 1, history)
		if (viewed != nil) != wantImages || agenttest.PromptHistoryJSON(t, history) != original {
			t.Fatal("incorrect image presence or mutated history")
		}
		got := projected[0].Content[0].(model.ToolResultPart)
		if !strings.Contains(got.ClientMetadata, "script_resumed") {
			t.Fatal("lost resume information")
		}
		return got.Output
	}
	for _, tc := range []struct {
		name   string
		reason string
	}{
		{"text", "does not accept image"},
		{"no-room", redaction.ImageOverBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restricted := limits
			if tc.name == "text" {
				restricted.Supported = false
			} else {
				restricted.Window = restricted.Output + prompt.ImageTokenEstimate - 1
			}
			got, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](project(t, restricted, false))
			if !ok || !strings.HasPrefix(got.Text, caption) || strings.Count(got.Text, tc.reason) != 2 || strings.Contains(got.Text, picture.Data) {
				t.Fatalf("omissions: %+v", got)
			}
		})
	}
	restricted := limits
	restricted.InputImages, restricted.ImageEdge = 1, 6
	got, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](project(t, restricted, true))
	if !ok || len(got.AdditionalImages) != 0 || !strings.Contains(got.Text, "Tool image 2 omitted") {
		t.Fatalf("expected one selected image: %+v", got)
	}
	cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(got.Data)))
	if err != nil || cfg.Width != 6 || cfg.Height != 3 {
		t.Fatalf("model image %dx%d: %v", cfg.Width, cfg.Height, err)
	}
	limits.InputImages = 2
	got, ok = model.AsToolResultOutputType[model.ToolResultOutputContentMedia](project(t, limits, true))
	if !ok || got.Data != picture.Data || len(got.AdditionalImages) != 1 || got.AdditionalImages[0] != picture || got.Text != caption {
		t.Fatal("full image set was not restored")
	}
	media.Text, media.ImageOffsets = "ABC", []int{1, 2}
	media.Data = "invalid image"
	v := &viewtools.Session{Limits: limits}
	projected, sent := v.ProjectInline(media, &imagelimits.InputImageBudget{Limits: limits, Count: 1, WireBytes: 1024})
	selected, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](projected)
	if !ok || !sent || selected.Data != picture.Data || len(selected.AdditionalImages) != 0 {
		t.Fatal("invalid image prevented delivery of the next image")
	}
	segments := selected.TextSegments()
	if !strings.HasPrefix(segments[0], "A\nTool image 1 omitted.") || !strings.HasSuffix(segments[0], "B") || segments[1] != "C" {
		t.Fatalf("omission changed text positions: %q", segments)
	}
	budget := limits.Budget(nil, history)
	if budget.Count != 0 || budget.Take(model.FilePart{MediaType: picture.MediaType, Data: pngData.Bytes()}) {
		t.Fatal("input attachments did not share the tool image budget")
	}
	size := imagelimits.ImageWireSize(model.FilePart{MediaType: picture.MediaType, Data: pngData.Bytes()})
	budget = imagelimits.InputImageBudget{Limits: limits, Count: 1, WireBytes: size - 1}
	if _, reason := v.InlinePicture(picture, &budget); reason != redaction.ImageOverBudget || budget.Count != 1 || budget.WireBytes != size-1 {
		t.Fatal("oversized image consumed the remaining budget")
	}
	budget.WireBytes++
	if _, reason := v.InlinePicture(picture, &budget); reason != "" || budget.Count != 0 || budget.WireBytes != 0 {
		t.Fatal("exactly fitting image did not consume the remaining budget")
	}
}

func TestCodeModeInlineAndSealedImages(t *testing.T) {
	s := agenttest.New(t)
	setTestImageReferenceSecrets(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	inline := func(width int) string {
		var data bytes.Buffer
		if err := png.Encode(&data, image.NewNRGBA(image.Rect(0, 0, width, 1))); err != nil {
			t.Fatal(err)
		}
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	}
	agenttest.WriteInputImage(t, s, "/sealed.png", image.Pt(4, 1))
	capture := &agenttest.InputImageCapture{Modalities: []string{"text", "image"}}
	capture.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.KnowledgeFixtureCall(t, "codemode", map[string]any{"code": fmt.Sprintf(`
text("first")
image(%q)
text("second")
image(await tools.view({path:"sealed.png"}))
text("third")
image(%q)
text("compare")`, inline(2), inline(3))}), nil
		}
		output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](agenttest.QuestionTestResults(call)["codemode-fixture"])
		if !ok || strings.Contains(output.Text, "compare") || strings.Contains(output.Text, "iVBOR") || !strings.Contains(output.Text, redaction.ImageViewURI) {
			t.Fatalf("expected only the image reference in tool output: %v", output)
		}
		requireScriptSequence(t, call.Prompt, "first", "png(2)", "second", "png(4)", "third", "png(3)", "compare")
		return agenttest.ResidentTextStream("Done."), nil
	}
	s.Model = capture
	agenttest.SubmitTest(t, s, chat.ID, "Inspect the images", "steer")
	if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(capture.Calls) != 2 {
		t.Fatal("missing model continuation")
	}
}
