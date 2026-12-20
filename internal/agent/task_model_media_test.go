package agent

import (
	"bytes"
	"context"
	"image"
	"strings"
	"testing"

	"clara/internal/relay"
	"clara/internal/runtimesettings"
	"clara/pkg/model"
)

func TestTaskMediaUsesSelectedModel(t *testing.T) {
	for _, test := range []struct{ parent, child, role string }{
		{"text", "vision", "researcher"},
		{"text", "vision", "pdf"},
		{"vision", "text", "researcher"},
		{"vision", "text", "pdf"},
	} {
		t.Run(test.parent+"_to_"+test.child+"/"+test.role, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			models := captureTaskModels(t, s,
				relay.Model{ID: "text", InternalEnabled: true, Modalities: []string{"text"}},
				relay.Model{ID: "vision", InternalEnabled: true, Modalities: []string{"text", "image"},
					Limits: runtimesettings.ModelLimits{ImageEdge: 8}},
			)
			parent, child := models[test.parent], models[test.child]

			parent.reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					return knowledgeFixtureCall(t, "subagent_task", map[string]any{
						"task_name": "inspect", "role": test.role, "model": test.child, "message": "Inspect the workspace document.",
					}), nil
				}
				return residentTextStream("Done."), nil
			}
			pdf := test.role == "pdf"
			vision := test.child == "vision"
			if vision && pdf {
				if err := s.Blobs.Write(ctx, "one", "/scan.pdf", pdfTaskFixture(t), 0600, false, false); err != nil {
					t.Fatal(err)
				}
			} else if vision {
				writeInputImage(t, s, "/scan.png", image.Pt(9, 5))
			}
			child.reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch {
				case vision && pdf && step == 1:
					return knowledgeFixtureCall(t, pdfInfoToolName, map[string]any{"path": "scan.pdf"}), nil
				case vision && pdf && step == 2:
					return knowledgeFixtureCall(t, pdfPageToolName, map[string]any{"path": "scan.pdf", "page": 2}), nil
				case vision && step == 1:
					return knowledgeFixtureCall(t, imageViewToolName, map[string]any{"path": "scan.png"}), nil
				}
				return residentTextStream("Inspection complete."), nil
			}

			sent, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
				Text: "Delegate document inspection", Selection: &ModelSelection{Alias: test.parent},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			requireNoPersistedInputImages(t, s, sent.TurnID)
			if len(parent.calls) != 2 {
				t.Fatalf("expected two parent requests, got %d", len(parent.calls))
			}
			for _, call := range parent.calls {
				parentVision := test.parent == "vision"
				if promptTool(call, imageViewToolName) != parentVision || promptTool(call, pdfReadToolName) != parentVision || len(imageParts(call.Prompt)) > 0 {
					t.Fatal("child model changed the parent's media tools or exposed child images")
				}
			}
			if pdf && !vision {
				result := questionTestResults(parent.calls[1])["subagent_task-fixture"]
				failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
				if len(child.calls) != 0 || !ok || !strings.Contains(strings.ToLower(failure.Error.Error()), "image") {
					t.Fatalf("text-only PDF task made %d requests and returned %+v", len(child.calls), result)
				}
				return
			}
			requirePromptText(t, memoryToolResult(t, parent.calls[1], "subagent_task"), "Inspection complete.")
			if len(child.calls) == 0 {
				t.Fatal("selected child model received no requests")
			}
			first := child.calls[0]
			if promptTool(first, imageViewToolName) != (vision && !pdf) || promptTool(first, pdfReadToolName) ||
				promptTool(first, pdfInfoToolName) != pdf || promptTool(first, pdfPageToolName) != pdf {
				t.Fatal("child media tools do not match its model and role")
			}
			if pdf {
				requirePromptText(t, memoryToolResult(t, child.calls[len(child.calls)-1], pdfInfoToolName), "PDF pages: 2.")
			}
			if vision {
				images := imageParts(child.calls[len(child.calls)-1].Prompt)
				if len(images) != 1 || !strings.HasPrefix(images[0].MediaType, "image/") || len(images[0].Data) == 0 {
					t.Fatal("vision child did not receive the requested image")
				}
				config, _, err := image.DecodeConfig(bytes.NewReader(images[0].Data))
				if err != nil || max(config.Width, config.Height) != 8 {
					t.Fatalf("child image %dx%d did not use its model's long side limit: %v", config.Width, config.Height, err)
				}
			}
		})
	}
}
