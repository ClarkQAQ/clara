package subagent_test

import (
	"bytes"
	"context"
	"image"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
)

func TestTaskMediaUsesSelectedModel(t *testing.T) {
	for _, test := range []struct{ parent, child, role string }{
		{"text", "vision", "researcher"},

		{"vision", "text", "researcher"},
	} {
		t.Run(test.parent+"_to_"+test.child+"/"+test.role, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			models := agenttest.CaptureTaskModels(t, s,
				relay.Model{ID: "text", InternalEnabled: true, Modalities: []string{"text"}},
				relay.Model{ID: "vision", InternalEnabled: true, Modalities: []string{"text", "image"},
					Limits: runtimesettings.ModelLimits{ImageEdge: 8}},
			)
			parent, child := models[test.parent], models[test.child]

			parent.Reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{
						"name": "inspect", "wait": true, "role": test.role, "model": test.child, "task": "Inspect the workspace document.",
					}), nil
				}
				return agenttest.ResidentTextStream("Done."), nil
			}

			vision := test.child == "vision"
			if vision {
				agenttest.WriteInputImage(t, s, "/scan.png", image.Pt(9, 5))
			}
			child.Reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch {
				case vision && step == 1:
					return agenttest.KnowledgeFixtureCall(t, redaction.ImageViewToolName, map[string]any{"path": "scan.png"}), nil
				}
				return agenttest.ResidentTextStream("Inspection complete."), nil
			}

			sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
				Text: "Delegate document inspection", Selection: &composer.ModelSelection{Alias: test.parent},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			agenttest.RequireNoPersistedInputImages(t, s, sent.TurnID)
			if len(parent.Calls) != 2 {
				t.Fatalf("expected two parent requests, got %d", len(parent.Calls))
			}
			for _, call := range parent.Calls {
				parentVision := test.parent == "vision"
				if agenttest.PromptTool(call, redaction.ImageViewToolName) != parentVision || agenttest.PromptTool(call, "pdf_read") || len(agenttest.ImageParts(call.Prompt)) > 0 {
					t.Fatal("child model changed the parent's media tools or exposed child images")
				}
			}
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, parent.Calls[1], "clara__subagent__spawn"), "Inspection complete.")
			if len(child.Calls) == 0 {
				t.Fatal("selected child model received no requests")
			}
			first := child.Calls[0]
			if agenttest.PromptTool(first, redaction.ImageViewToolName) != vision || agenttest.PromptTool(first, "pdf_read") {
				t.Fatal("child media tools do not match its model and role")
			}
			if vision {
				images := agenttest.ImageParts(child.Calls[len(child.Calls)-1].Prompt)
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
