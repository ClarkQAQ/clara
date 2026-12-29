package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/knowledge"
	"clara/internal/relay"
	"clara/internal/requestlog"
	"clara/internal/runtimesettings"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const pdfTaskReport = "Page 2 contains the scanned figure."

func pdfTaskFixture(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("../pdfrender/testdata/pages.pdf")
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func writePDFRelayFixture(w http.ResponseWriter, name string, args map[string]any, reply string) {
	w.Header().Set("Content-Type", "text/event-stream")
	var item map[string]any
	if name == "" {
		item = map[string]any{"type": "message", "id": "msg_fixture", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": reply}}}
	} else {
		input, _ := json.Marshal(args)
		action := fixtureToolCall("", name, string(input))
		item = map[string]any{"type": "function_call", "id": "fc_" + name,
			"call_id": name + "-fixture", "name": action.ToolCallName, "arguments": action.ToolCallInput}
	}
	raw, _ := json.Marshal(item)
	fmt.Fprintf(w, `data: {"type":"response.output_item.added","output_index":0,"item":%s}`+"\n\n", raw)
	if name == "" {
		fmt.Fprintf(w, `data: {"type":"response.output_text.delta","item_id":"msg_fixture","delta":%q}`+"\n\n", reply)
	}
	fmt.Fprintf(w, `data: {"type":"response.output_item.done","output_index":0,"item":%s}`+"\n\n", raw)
	fmt.Fprintf(w, `data: {"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[%s]}}`+"\n\n", raw)
}

func TestPDFTaskSendsLatestPageOnlyToChildModel(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	if err := s.DB.RequestSetting.UpdateOneID(1).SetRecordBodies(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const filename = "scan.pdf"
	if err := s.Blobs.Write(ctx, "one", "/"+filename, []byte("draft before attachment"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "Inspect the second page", Paths: []string{"/" + filename}, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", "/"+filename, pdfTaskFixture(t), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	attachment := (agentfs.Target{Scheme: "local", Path: submittedFilePath(t, s, sent.MessageID, 0)}).String()
	var steps atomic.Int32
	requests := make(chan []byte, 5)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- body:
		default:
			t.Error("unexpected extra PDF model request")
		}
		switch steps.Add(1) {
		case 1:
			writePDFRelayFixture(w, "pdf_read", map[string]any{
				"path": attachment, "question": "Inspect page 2.",
			}, "")
		case 2:
			writePDFRelayFixture(w, "pdf_info", map[string]any{"path": attachment}, "")
		case 3:
			writePDFRelayFixture(w, "pdf_page", map[string]any{"path": attachment, "page": 2, "width": 800}, "")
		case 4:
			writePDFRelayFixture(w, "", nil, pdfTaskReport)
		default:
			writePDFRelayFixture(w, "", nil, "The scan has been reviewed.")
		}
	}))
	t.Cleanup(upstream.Close)
	useTestModelRelayWithModel(t, s, upstream.URL, "responses", relay.Model{
		Modalities: []string{"text", "image"}, Limits: runtimesettings.ModelLimits{ImageOutputPixels: 80_000},
	})
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 5 {
		t.Fatalf("expected five model requests, got %d", len(requests))
	}
	for step := 1; step <= 5; step++ {
		raw := <-requests
		if bytes.Contains(raw, []byte("data:application/pdf;base64,")) {
			t.Fatalf("request %d received the original PDF", step)
		}
		var input imageWireInput
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		urls := input.imageURLs(t)
		if step != 4 && len(urls) != 0 {
			t.Fatalf("request %d received %d unexpected page images", step, len(urls))
		}
		switch step {
		case 1:
			if !bytes.Contains(raw, []byte("Attachment: "+attachment)) {
				t.Fatal("parent model was not given the conversation attachment path")
			}
			if !bytes.Contains(raw, []byte(`await tools.pdf_read({path, question})`)) {
				t.Fatal("parent model was not told how to delegate PDF reading")
			}
		case 3:
			if !bytes.Contains(raw, []byte("PDF pages: 2.")) {
				t.Fatal("child model did not receive the PDF page count")
			}
		case 4:
			if len(urls) != 1 {
				t.Fatalf("child received %d page images, want 1", len(urls))
			}
			encoded, ok := strings.CutPrefix(urls[0], "data:image/jpeg;base64,")
			if !ok {
				t.Fatal("child did not receive a JPEG page image")
			}
			image, err := jpeg.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
			if err != nil || image.Width != 200 || image.Height != 400 {
				t.Fatalf("invalid rendered page: %+v, %v", image, err)
			}
			if !bytes.Contains(raw, []byte("PDF page 2 of 2 rendered.")) {
				t.Fatal("child received a page image without a matching page result")
			}
		case 5:
			if !bytes.Contains(raw, []byte(pdfTaskReport)) {
				t.Fatal("parent did not receive the child's page-specific report")
			}
		}
	}
	requireNoPersistedInputImages(t, s, sent.TurnID)
	logs, err := s.DB.RequestLog.Query().Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 5 {
		t.Fatalf("expected five request logs, got %d, %v", len(logs), err)
	}
	store := requestlog.New(s.DB)
	for _, direction := range []string{"input", "output"} {
		pageBody, err := store.Body(ctx, logs[3].ID, direction)
		if err != nil || pageBody.State != requestlog.StateOmitted || len(pageBody.Data) != 0 {
			t.Fatalf("the page image request %s was logged: state=%q, size=%d, error=%v", direction, pageBody.State, len(pageBody.Data), err)
		}
	}
}

func TestPDFTaskRechecksPageSource(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		name := "replaced_workspace_file"
		if revoke {
			name = "revoked_shared_pdf"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			account := "one"
			const filename = "scan.pdf"
			fixture := pdfTaskFixture(t)
			if err := s.Blobs.Write(ctx, "one", "/"+filename, fixture, 0600, false, false); err != nil {
				t.Fatal(err)
			}
			source := path.Join(agentfs.MountRoot, filename)
			change := func() error {
				return s.Blobs.Write(ctx, "one", "/"+filename, []byte("unavailable page"), 0600, false, true)
			}
			if revoke {
				space, _ := createTestKnowledge(t, s, "Report appendix")
				err := s.Blobs.Write(ctx, "one", path.Join(space.Path, filename), fixture, 0600, false, false)
				if err != nil {
					t.Fatal(err)
				}
				account = "two"
				sharefixture.Join(t, ctx, s.Blobs, "one", account, blob.ShareTarget{EntryID: space.ID}, knowledge.RoleViewer)
				source = path.Join(agentfs.SharedRoot, space.ID, filename)
				change = func() error { return s.Blobs.RemoveMember(ctx, "one", space.ID, account) }
			}
			uri := (agentfs.Target{Scheme: "local", Path: source}).String()
			chat, err := s.Create(ctx, account, "Inspect PDF", false)
			if err != nil {
				t.Fatal(err)
			}
			capture := &inputImageCapture{modalities: []string{"text", "image"}}
			capture.reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				switch step {
				case 1:
					return knowledgeFixtureCall(t, "subagent_task", map[string]any{
						"task_name": "read_pdf", "role": "pdf", "message": "Inspect page 2 of " + uri,
					}), nil
				case 2:
					return knowledgeFixtureCall(t, "pdf_page", map[string]any{"path": uri, "page": 2}), nil
				case 3:
					if err := change(); err != nil {
						return nil, err
					}
					return knowledgeFixtureCall(t, "pdf_info", map[string]any{"path": uri}), nil
				default:
					return residentTextStream(pdfTaskReport), nil
				}
			}
			s.Model = capture
			sent, err := s.Submit(ctx, account, chat.ID, SubmitInput{Text: "Inspect the PDF", Mode: "steer"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(capture.calls) != 5 {
				t.Fatalf("expected five model requests, got %d", len(capture.calls))
			}
			child := capture.calls[1]
			if len(availableTools(child)) != 2 || !promptTool(child, "pdf_info") || !promptTool(child, "pdf_page") {
				t.Fatalf("PDF child was not limited to its two tools: %+v", child.Tools)
			}
			if images := imageParts(capture.calls[2].Prompt); len(images) != 1 || images[0].MediaType != "image/jpeg" {
				t.Fatal("child did not receive the authorized PDF page")
			}
			if images := imageParts(capture.calls[3].Prompt); len(images) != 0 {
				t.Fatalf("child received %d page images after the source changed", len(images))
			}
			result := questionTestResults(capture.calls[3])["pdf_info-fixture"]
			if _, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result); !ok {
				t.Fatalf("reading the changed file did not return an error: %+v", result)
			}
			if report := memoryToolResult(t, capture.calls[4], "subagent_task"); !strings.Contains(report, pdfTaskReport) {
				t.Fatalf("parent did not receive the page-specific report: %q", report)
			}
			requireNoPersistedInputImages(t, s, sent.TurnID)
		})
	}
}

func pdfWithPages(count int) []byte {
	var data, kids bytes.Buffer
	offsets := []int{0}
	write := func(content string) {
		offset := data.Len()
		fmt.Fprintf(&data, "%d 0 obj\n%s\nendobj\n", len(offsets), content)
		offsets = append(offsets, offset)
	}
	data.WriteString("%PDF-1.4\n")
	for i := range count {
		fmt.Fprintf(&kids, "%d 0 R ", i+3)
	}
	write("<< /Type /Catalog /Pages 2 0 R >>")
	write(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", count, kids.String()))
	for range count {
		write("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Resources << >> >>")
	}
	start := data.Len()
	fmt.Fprintf(&data, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&data, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&data, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), start)
	return data.Bytes()
}

func TestPDFTaskRepeatedRendersAndFileSizeLimit(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	fixture := pdfWithPages(21)
	if err := s.Blobs.Write(ctx, "one", "/scan.pdf", fixture, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	modelLimits := imageModelLimits(nil)
	modelLimits.ImageEdge = 800
	views := newImageViewSession(files, nil, "", "", modelLimits)
	tools := views.pdfTools()
	info := knowledgeFixtureTool(t, tools, "pdf_info")
	page := knowledgeFixtureTool(t, tools, "pdf_page")
	tooWide, err := page.Run(ctx, model.ToolCall{ID: "too-wide", Name: "pdf_page", Input: `{"path":"scan.pdf","page":1,"width":801}`})
	if err != nil || !tooWide.IsError || !strings.Contains(tooWide.Content, "800 pixels") {
		t.Fatalf("rendering beyond the model's width limit: %+v, %v", tooWide, err)
	}
	for i := 0; i < 22; i++ {
		pageCall := model.ToolCall{ID: fmt.Sprintf("render-%d", i), Name: "pdf_page",
			Input: fmt.Sprintf(`{"path":"scan.pdf","page":%d,"width":800}`, i%21+1)}
		result, err := page.Run(ctx, pageCall)
		if err != nil || result.IsError {
			t.Fatalf("render %d failed: %+v, %v", i, result, err)
		}
	}
	limits := runtimesettings.Defaults()
	limits.Storage.MaxFileBytes = int64(len(fixture) - 1)
	settings, err := runtimesettings.OpenWithDefaults(ctx, s.DB, limits)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(settings)
	tooLarge, err := info.Run(ctx, model.ToolCall{ID: "info", Name: "pdf_info", Input: `{"path":"scan.pdf"}`})
	if err != nil || !tooLarge.IsError || !strings.Contains(tooLarge.Content, "size limit") {
		t.Fatalf("reading an oversized PDF: %+v, %v", tooLarge, err)
	}
}

func TestPDFTaskGatesOnVisionInBothModes(t *testing.T) {
	for _, test := range []struct {
		name                 string
		vision, plan, device bool
	}{
		{name: "text_only"},
		{name: "text_only_in_plan_mode", plan: true},
		{name: "vision", vision: true},
		{name: "vision_in_plan_mode", vision: true, plan: true},
		{name: "vision_with_device", vision: true, device: true},
		{name: "vision_in_plan_mode_with_device", vision: true, plan: true, device: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			if test.device {
				desktopSocket(t, s, offlineDesktop(t, s))
			}
			chat := ordinaryTest(t, s)
			if test.plan {
				if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			capture := &inputImageCapture{modalities: []string{"text"}}
			if test.vision {
				capture.modalities = append(capture.modalities, "image")
				if err := s.Blobs.Write(ctx, "one", "/scan.pdf", pdfTaskFixture(t), 0600, false, false); err != nil {
					t.Fatal(err)
				}
			}
			capture.reply = func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step == 1 {
					return knowledgeFixtureCall(t, "subagent_task", map[string]any{
						"task_name": "read_pdf", "role": "pdf", "message": "Inspect scan.pdf",
					}), nil
				}
				if test.vision && step == 2 {
					return knowledgeFixtureCall(t, "pdf_info", map[string]any{"path": "scan.pdf"}), nil
				}
				return residentTextStream("Checked PDF access."), nil
			}
			s.Model = capture
			sent := submitTest(t, s, chat.ID, "Inspect the document", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			wantCalls := 2
			if test.vision {
				wantCalls = 4
			}
			if len(capture.calls) != wantCalls {
				t.Fatalf("expected %d model requests, got %d", wantCalls, len(capture.calls))
			}
			parent := capture.calls[0]
			if promptTool(parent, "pdf_read") != test.vision || promptTool(parent, "pdf_info") || promptTool(parent, "pdf_page") || !promptTool(parent, "subagent_task") {
				t.Fatal("parent was offered tools outside the selected model and mode")
			}
			if strings.Contains(promptLayerText(parent, model.MessageRoleDeveloper), `await tools.pdf_read({path, question})`) != test.vision {
				t.Fatal("parent PDF guidance did not match vision support")
			}
			if test.vision {
				child := capture.calls[1]
				requirePromptText(t, promptLayerText(child, model.MessageRoleDeveloper), "await tools.pdf_info({path})", "image(await tools.pdf_page({path, page}))")
				for _, name := range []string{"pwd", "read", "glob", "grep", "shell", "clara__terminal__open"} {
					if promptTool(child, name) != test.plan {
						t.Errorf("unexpected PDF child availability of %s", name)
					}
				}
				if test.plan {
					requirePromptText(t, promptLayerText(child, model.MessageRoleDeveloper), "Current mode: plan")
				}
				requirePromptText(t, memoryToolResult(t, capture.calls[2], "pdf_info"), "PDF pages: 2.")
			} else {
				result := questionTestResults(capture.calls[1])["subagent_task-fixture"]
				failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result)
				if !ok || !strings.Contains(strings.ToLower(failure.Error.Error()), "image") {
					t.Fatalf("explicit delegation did not report the need for a vision model: %+v", result)
				}
			}
			requireNoPersistedInputImages(t, s, sent.TurnID)
		})
	}
}

type pdfWaitFixture struct {
	tool.TaskBackend
	cancel                func()
	waits, spawns, closed int
	wait                  time.Duration
}

func (f *pdfWaitFixture) Spawn(context.Context, tool.TaskSpec) (tool.TaskInfo, error) {
	f.spawns++
	return tool.TaskInfo{ID: "reading-pdf"}, nil
}

func (f *pdfWaitFixture) Wait(ctx context.Context, target string, timeout time.Duration) (tool.TaskInfo, error) {
	f.waits++
	f.wait = timeout
	if f.cancel != nil {
		f.cancel()
		return tool.TaskInfo{}, ctx.Err()
	}
	if f.waits == 1 {
		return tool.TaskInfo{}, context.DeadlineExceeded
	}
	return tool.TaskInfo{ID: target, Status: "completed", Result: pdfTaskReport}, nil
}

func (f *pdfWaitFixture) CloseTask(ctx context.Context, name string) error {
	f.closed++
	return ctx.Err()
}

func TestPDFWaitContinuesOrCancelsExistingTask(t *testing.T) {
	s := testService(t)
	if err := s.Blobs.Write(t.Context(), "one", "/scan.pdf", pdfTaskFixture(t), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	views := newImageViewSession(agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}, nil, "", "", imageModelLimits(nil))
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{TaskWait: 17 * time.Minute})
	call := model.ToolCall{ID: "pdf", Name: "pdf_read", Input: `{"path":"scan.pdf"}`}
	tasks := &pdfWaitFixture{}
	result, err := views.pdfReadTool(tasks).Run(ctx, call)
	if err != nil || result.IsError || !strings.Contains(result.Content, "wait_agent") || !strings.Contains(result.Content, "reading-pdf") || tasks.closed != 0 || tasks.wait != 17*time.Minute {
		t.Fatalf("task ended after one wait: %+v, result=%+v, err=%v", tasks, result, err)
	}
	result, err = tool.WaitAgent(tasks).Run(ctx, model.ToolCall{ID: "wait", Name: "wait_agent", Input: `{"target":"reading-pdf"}`})
	if err != nil || !strings.Contains(result.Content, pdfTaskReport) || tasks.spawns != 1 || tasks.waits != 2 || tasks.closed != 0 {
		t.Fatalf("resume: %+v, result=%+v, err=%v", tasks, result, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	tasks = &pdfWaitFixture{cancel: cancel}
	_, err = views.pdfReadTool(tasks).Run(canceled, call)
	if !errors.Is(err, context.Canceled) || tasks.closed != 1 {
		t.Fatalf("cancel: %+v err=%v", tasks, err)
	}
}
