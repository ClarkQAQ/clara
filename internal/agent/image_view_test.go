package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/agentfs"
	"clara/internal/requestlog"
	"clara/internal/secret"
	"clara/pkg/model"
)

const imageViewTestName = "image_view"

func TestImageProjectionPreservesCodeModeResume(t *testing.T) {
	history := []model.Message{
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "local", ToolName: "codemode", Input: "image(file)"},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "local", Output: model.ToolResultOutputContentText{Text: "done"},
				ClientMetadata: `{"script_images":["unavailable"],"script_resumed":true}`},
		}},
	}
	view := &imageViewSession{}
	projected, _ := view.project(t.Context(), requestPrompt{}, 1, history)
	request := model.ProjectScriptResumes(projected)
	if len(request) != 1 || request[0].Role != model.MessageRoleUser {
		t.Fatal("image projection restored a synthetic tool call")
	}
	part, ok := model.AsMessagePart[model.TextPart](request[0].Content[0])
	if !ok || !strings.Contains(part.Text, "unknown image reference") {
		t.Fatal("resumed image error missing from request")
	}
}

func setTestImageReferenceSecrets(t *testing.T, s *Service) {
	t.Helper()
	var err error
	s.ImageReferenceSecrets, err = secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
}

type imageViewWireMessage struct {
	Type       string
	Role       string
	CallID     string `json:"call_id"`
	ToolCallID string `json:"tool_call_id"`
	Content    json.RawMessage
}

type imageViewWireRequest struct {
	Input    []imageViewWireMessage
	Messages []imageViewWireMessage
	Tools    json.RawMessage
}

func (m imageViewWireMessage) pictures(t *testing.T) []image.Point {
	t.Helper()
	if len(m.Content) == 0 || m.Content[0] != '[' {
		return nil
	}
	var parts []struct {
		Type     string
		ImageURL json.RawMessage `json:"image_url"`
	}
	if err := json.Unmarshal(m.Content, &parts); err != nil {
		t.Fatal(err)
	}
	var pictures []image.Point
	for _, part := range parts {
		var url string
		switch part.Type {
		case "input_image":
			if err := json.Unmarshal(part.ImageURL, &url); err != nil {
				t.Fatal(err)
			}
		case "image_url":
			var source struct{ URL string }
			if err := json.Unmarshal(part.ImageURL, &source); err != nil {
				t.Fatal(err)
			}
			url = source.URL
		default:
			continue
		}
		encoded, ok := strings.CutPrefix(url, "data:image/png;base64,")
		if !ok {
			t.Fatal("expected a PNG data URL from image_view")
		}
		bitmap, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
		if err != nil {
			t.Fatal(err)
		}
		pictures = append(pictures, bitmap.Bounds().Size())
	}
	return pictures
}

func writeImageViewFixtureResponse(t *testing.T, w http.ResponseWriter, completions bool, paths []string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(value any) {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	var responses []map[string]any
	var calls []map[string]any
	for i, path := range paths {
		arguments, _ := json.Marshal(map[string]string{"path": path})
		action := fixtureToolCall("", imageViewTestName, string(arguments))
		callID := fmt.Sprintf("call_view_%d", i)
		if completions {
			calls = append(calls, map[string]any{"index": i, "id": callID, "type": "function",
				"function": map[string]any{"name": action.ToolCallName, "arguments": action.ToolCallInput}})
			continue
		}
		item := map[string]any{"type": "function_call", "id": "fc_" + callID,
			"call_id": callID, "name": action.ToolCallName, "arguments": action.ToolCallInput}
		emit(map[string]any{"type": "response.output_item.added", "output_index": i, "item": item})
		emit(map[string]any{"type": "response.output_item.done", "output_index": i, "item": item})
		responses = append(responses, item)
	}
	if completions {
		delta, reason := map[string]any{"content": "Images inspected."}, "stop"
		if len(calls) > 0 {
			delta, reason = map[string]any{"tool_calls": calls}, "tool_calls"
		}
		emit(map[string]any{"id": "chatcmpl_view", "model": "fixture", "choices": []any{
			map[string]any{"index": 0, "delta": delta, "finish_reason": reason},
		}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	if len(responses) == 0 {
		emit(map[string]any{"type": "response.output_text.delta", "item_id": "msg_view", "delta": "Images inspected."})
		responses = append(responses, map[string]any{"id": "msg_view", "type": "message", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": "Images inspected."}}})
	}
	emit(map[string]any{"type": "response.completed", "response": map[string]any{
		"id": "resp_view", "object": "response", "model": "fixture", "status": "completed", "output": responses,
	}})
}

func TestImageViewSendsHistoricalAndRelativePicturesThroughRelay(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			writeInputImage(t, s, "/\u5386\u53f2\u622a\u56fe.png", image.Pt(8, 5))
			writeInputImage(t, s, "/\u5de5\u4f5c\u533a\u622a\u56fe.png", image.Pt(12, 9))
			initial, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{"/\u5386\u53f2\u622a\u56fe.png"}, Mode: "steer"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.RequestSetting.UpdateOneID(1).SetRecordBodies(true).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			historical := agentfs.Target{Scheme: "local", Path: submittedFilePath(t, s, initial.MessageID, 0)}
			var steps atomic.Int32
			requests := make(chan imageViewWireRequest, 4)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request imageViewWireRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				select {
				case requests <- request:
				default:
					t.Error("unexpected extra model request")
				}
				var paths []string
				if steps.Add(1) == 1 {
					paths = []string{historical.String(), "\u5de5\u4f5c\u533a\u622a\u56fe.png"}
				}
				writeImageViewFixtureResponse(t, w, r.URL.Path == "/v1/chat/completions", paths)
			}))
			t.Cleanup(upstream.Close)
			useTestModelRelay(t, s, upstream.URL, protocol)
			sent := submitTest(t, s, chat.ID, "Compare the two pictures", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			requireNoPersistedInputImages(t, s, sent.TurnID)
			if len(requests) != 2 {
				t.Fatalf("expected two upstream requests, got %d", len(requests))
			}
			first := <-requests
			if !strings.Contains(string(first.Tools), `"name":"codemode"`) || strings.Contains(string(first.Tools), `"name":"image_view"`) {
				t.Fatal("image_view must be script-only")
			}
			for _, message := range append(first.Input, first.Messages...) {
				if len(message.pictures(t)) > 0 {
					t.Fatal("historical image sent before the tool call")
				}
			}
			second := <-requests
			var outputs []string
			var pictures []image.Point
			for _, message := range append(second.Input, second.Messages...) {
				switch {
				case message.Type == "function_call_output":
					outputs = append(outputs, message.CallID)
				case message.Role == "tool":
					outputs = append(outputs, message.ToolCallID)
				}
				if images := message.pictures(t); len(images) != 0 {
					if message.Role != "user" || len(outputs) != 2 {
						t.Fatal("image_view pixels arrived before the paired tool replies")
					}
					pictures = append(pictures, images...)
				}
			}
			slices.Sort(outputs)
			slices.SortFunc(pictures, func(a, b image.Point) int { return a.X - b.X })
			if !slices.Equal(outputs, []string{"call_view_0", "call_view_1"}) ||
				!slices.Equal(pictures, []image.Point{image.Pt(8, 5), image.Pt(12, 9)}) {
				t.Fatalf("tool replies = %v, decoded images = %v", outputs, pictures)
			}
			logs := requestlog.New(s.DB)
			entries, err := s.DB.RequestLog.Query().Order(logrow.ByID()).All(ctx)
			if err != nil || len(entries) != 2 {
				t.Fatalf("relay request logs = %d, %v", len(entries), err)
			}
			input, err := logs.Body(ctx, entries[0].ID, "input")
			if err != nil || input.State != "saved" {
				t.Fatalf("text-only first request body = %q, %v", input.State, err)
			}
			for _, item := range []struct {
				id        int64
				direction string
				state     string
			}{
				{entries[0].ID, "output", requestlog.StatePrivate},
				{entries[1].ID, "input", requestlog.StateOmitted},
				{entries[1].ID, "output", requestlog.StateOmitted},
			} {
				body, err := logs.Body(ctx, item.id, item.direction)
				if err != nil || body.State != item.state || len(body.Data) != 0 {
					t.Fatalf("logged private %s body: state=%q, size=%d, error=%v", item.direction, body.State, len(body.Data), err)
				}
			}
		})
	}
}

func TestImageViewExpiresOnRunResume(t *testing.T) {
	s := testService(t)
	chat := ordinaryTest(t, s)
	writeInputImage(t, s, "/resume-view.png", image.Pt(7, 5))
	submitTest(t, s, chat.ID, "Read the picture", "steer")
	j := nextJob(t, s, chat.ID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	capture := &inputImageCapture{modalities: []string{"text", "image"}}
	capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": "resume-view.png"}), nil
		}
		if files := imageParts(call.Prompt); len(files) != 1 {
			t.Fatalf("live tool result images = %d", len(files))
		}
		cancel()
		return nil, ctx.Err()
	}
	s.Model = capture
	if err := s.run(ctx, j); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted run = %v", err)
	}
	resumed := &inputImageCapture{modalities: []string{"text", "image"}}
	resumed.reply = func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if files := imageParts(call.Prompt); len(files) != 0 {
			t.Fatalf("expired tool result replayed %d images", len(files))
		}
		result, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)[imageViewTestName+"-fixture"])
		if !ok || result.Error == nil || !strings.Contains(result.Error.Error(), imageViewTestName) {
			t.Fatal("expired result did not ask the agent to reopen the image")
		}
		return residentTextStream("The image can be opened again."), nil
	}
	s.Model = resumed
	if err := s.run(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if len(resumed.calls) != 1 {
		t.Fatalf("resumed run made %d model calls", len(resumed.calls))
	}
	requireNoPersistedInputImages(t, s, j.turn)

	textOnly := &inputImageCapture{modalities: []string{"text"}}
	textOnly.reply = func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		result, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](questionTestResults(call)[imageViewTestName+"-fixture"])
		if !ok || result.Error == nil || !strings.Contains(result.Error.Error(), "does not accept image inputs") {
			t.Fatal("historical viewer result did not reflect the switch to a text-only model")
		}
		if promptTool(call, imageViewTestName) || len(imageParts(call.Prompt)) != 0 {
			t.Fatal("text-only model received vision capability")
		}
		return residentTextStream("I can still use the text history."), nil
	}
	s.Model = textOnly
	followup := submitTest(t, s, chat.ID, "Continue in text", "steer")
	if err := s.run(t.Context(), nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	requireNoPersistedInputImages(t, s, followup.TurnID)
}

func TestImageViewLifetimes(t *testing.T) {
	for _, lifetime := range []imageLifetime{imageTurn, imageLoop, imagePersistent} {
		t.Run(string(lifetime), func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			setTestImageReferenceSecrets(t, s)
			chat := ordinaryTest(t, s)
			const path = "view-lifetime.png"
			writeInputImage(t, s, "/"+path, image.Pt(7, 5))
			var reference string
			capture := &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": path, "lifetime": lifetime}), nil
				case 2:
					if got := len(imageParts(call.Prompt)); got != 1 {
						t.Fatalf("first request after image_view contains %d images", got)
					}
					value, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](questionTestResults(call)[imageViewTestName+"-fixture"])
					_, reference, _ = strings.Cut(value.Text, imageViewURI)
					if !ok || reference == "" || strings.Contains(value.Text, path) {
						t.Fatal("image_view did not return an opaque reference")
					}
					return knowledgeFixtureCall(t, "stat", map[string]any{"path": "local:///mnt"}), nil
				case 3:
					if lifetime != imageTurn {
						requireStableRequestPrefix(t, capture.calls[1], call)
					}
					if got := len(imageParts(call.Prompt)); (got == 1) != (lifetime != imageTurn) {
						t.Fatalf("second request after image_view contains %d images", got)
					}
					return residentTextStream("Read the picture."), nil
				default:
					t.Fatalf("unexpected model step %d", step)
					return nil, nil
				}
			}
			s.Model = capture
			first := submitTest(t, s, chat.ID, "Open the picture", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			requireNoPersistedInputImages(t, s, first.TurnID)

			capture = &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				got := len(imageParts(call.Prompt))
				if step == 1 && lifetime != imagePersistent {
					if got != 0 {
						t.Fatalf("new Agent Loop contains %d short-lived images", got)
					}
					output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](questionTestResults(call)[imageViewTestName+"-fixture"])
					if !ok || !strings.Contains(output.Text, imageViewURI+reference) {
						t.Fatal("historical output did not keep its image reference")
					}
					return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": imageViewURI + reference, "lifetime": imageTurn}), nil
				}
				if got != 1 {
					t.Fatalf("reopened request contains %d images", got)
				}
				return residentTextStream("Read it again."), nil
			}
			s.Model = capture
			second := submitTest(t, s, chat.ID, "Review the picture again", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			requireNoPersistedInputImages(t, s, second.TurnID)
		})
	}
}

func TestImageViewAvailabilityMatchesModelAndMode(t *testing.T) {
	for _, test := range []struct {
		name           string
		plan, resident bool
		vision         bool
	}{
		{name: "plan mode", plan: true, vision: true},
		{name: "resident", resident: true, vision: true},
		{name: "text-only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			chat := ordinaryTest(t, s)
			if test.resident {
				var err error
				chat, err = s.Clara.Ensure(ctx, "one")
				if err != nil {
					t.Fatal(err)
				}
			}
			if test.plan {
				if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			writeInputImage(t, s, "/mode-view.png", image.Pt(6, 5))
			capture := &inputImageCapture{modalities: []string{"text"}}
			if test.vision {
				capture.modalities = append(capture.modalities, "image")
			}
			capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if promptTool(call, imageViewTestName) != test.vision {
					t.Fatalf("image_view availability does not match the selected model")
				}
				if test.vision && step == 1 {
					return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": "mode-view.png"}), nil
				}
				if test.vision && len(imageParts(call.Prompt)) != 1 {
					t.Fatal("image_view did not deliver the image")
				}
				return residentTextStream(""), nil
			}
			s.Model = capture
			inspection, err := s.InspectContext(ctx, "one", chat.ID, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(inspection.Tools, func(tool ContextTool) bool { return tool.Name == imageViewTestName }) ||
				!slices.ContainsFunc(inspection.Tools, func(tool ContextTool) bool { return tool.Name == "codemode" }) {
				t.Fatal("context inspection should list only the direct Code Mode entry for image_view")
			}
			sent := submitTest(t, s, chat.ID, "Inspect a workspace image", "steer")
			j := nextJob(t, s, chat.ID)
			if test.resident {
				err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
			} else {
				err = s.run(ctx, j)
			}
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := 1
			if test.vision {
				wantCalls++
			}
			if len(capture.calls) != wantCalls {
				t.Fatalf("model calls = %d, want %d", len(capture.calls), wantCalls)
			}
			requireNoPersistedInputImages(t, s, sent.TurnID)
		})
	}
}

func TestResearcherImageViewKeepsImagesWithinTheTask(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	writeInputImage(t, s, "/researcher-view.png", image.Pt(9, 5))
	capture := &inputImageCapture{modalities: []string{"text", "image"}}
	capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !promptTool(call, imageViewTestName) {
			t.Error("vision model was not offered image_view")
			return nil, errors.New("expected image_view in the model request")
		}
		count := len(imageParts(call.Prompt))
		if step == 3 && count != 1 || step != 3 && count != 0 {
			t.Errorf("model request %d received %d image parts", step, count)
			return nil, errors.New("unexpected number of image parts")
		}
		switch step {
		case 1:
			return knowledgeFixtureCall(t, "subagent_task", map[string]any{
				"task_name": "research_picture", "role": "researcher", "message": "Read researcher-view.png",
			}), nil
		case 2:
			return knowledgeFixtureCall(t, imageViewTestName, map[string]any{"path": "researcher-view.png"}), nil
		default:
			return residentTextStream("Image inspected."), nil
		}
	}
	s.Model = capture
	sent := submitTest(t, s, chat.ID, "Delegate the visual inspection", "steer")
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(capture.calls) != 4 {
		t.Fatalf("expected two parent and two task requests, got %d", len(capture.calls))
	}
	requireNoPersistedInputImages(t, s, sent.TurnID)
}

func TestImageViewScriptOnlyProjectsSelectedImages(t *testing.T) {
	s := testService(t)
	setTestImageReferenceSecrets(t, s)
	chat := ordinaryTest(t, s)
	for i, name := range []string{"skip.png", "first.png", "last.png"} {
		writeInputImage(t, s, "/"+name, image.Pt(2+i, 1))
	}
	capture := &inputImageCapture{modalities: []string{"text", "image"}}
	capture.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return knowledgeFixtureCall(t, "codemode", map[string]any{"code": `
await tools.image_view({path:"skip.png"})
const first = await tools.image_view({path:"first.png"})
image(first)
image(first)
image(await tools.image_view({path:"last.png"}))
text("comparison complete")`}), nil
		}
		pictures := imageParts(call.Prompt)
		if len(pictures) != 2 {
			t.Fatalf("expected two selected pictures, got %d", len(pictures))
		}
		for i, picture := range pictures {
			cfg, err := png.DecodeConfig(bytes.NewReader(picture.Data))
			if err != nil || cfg.Width != 3+i {
				t.Fatalf("picture %d width %d: %v", i, cfg.Width, err)
			}
		}
		result, ok := questionTestResults(call)["codemode-fixture"].(model.ToolResultOutputContentText)
		if !ok || !strings.Contains(result.Text, "comparison complete") || strings.Count(result.Text, imageViewURI) != 2 {
			t.Fatalf("script result: %v", result)
		}
		return residentTextStream("Done."), nil
	}
	s.Model = capture
	sent := submitTest(t, s, chat.ID, "Compare the two pictures", "steer")
	if err := s.run(t.Context(), nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(capture.calls) != 2 {
		t.Fatal("missing model continuation")
	}
	requireNoPersistedInputImages(t, s, sent.TurnID)
}
