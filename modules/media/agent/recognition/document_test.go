package recognition_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool/ocr"
)

const docFixture = `{"object":"ocr.result","page_count":2,"pages":[{"index":0,"text":"First","finish_reason":"stop"},{"index":1,"text":"Last","finish_reason":"length"}],"usage":{"total_tokens":800}}`

func TestDocumentRecognitionSharesPagesWithChild(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.FormValue("purpose") != ocr.Text || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing default purpose or channel key")
		}
		io.WriteString(w, docFixture)
	}))
	defer upstream.Close()
	s := agenttest.New(t)
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: upstream.URL, Price: "1.5", Limits: runtimesettings.ToolLimits{OCRPages: 1}})
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Blobs.Write(ctx, "one", "/scan.docx", []byte("test"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Read my document", Paths: []string{"/scan.docx"}, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	path := agenttest.SubmittedFilePath(t, s, sent.MessageID, 0)
	language := &agenttest.InputImageCapture{Modalities: []string{"text"}}
	language.Reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			if !agenttest.PromptTool(call, ocr.ToolName) || agenttest.PromptTool(call, "pdf_read") {
				t.Fatal("OCR should work independently of vision")
			}
			agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "await tools.clara__document__ocr(")
			return agenttest.KnowledgeFixtureCall(t, ocr.ToolName, map[string]any{"path": path, "limit": 100}), nil
		case 2:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, ocr.ToolName), `"page_count":2`, `"page":1`, "First", `"next_page":2`)
			return agenttest.KnowledgeFixtureCall(t, "clara__subagent__spawn", map[string]any{"wait": true, "name": "verify", "role": "researcher", "task": "Read the second page"}), nil
		case 3:
			if !agenttest.PromptTool(call, ocr.ToolName) {
				t.Error("document tool missing from child")
			}
			return agenttest.KnowledgeFixtureCall(t, ocr.ToolName, map[string]any{"path": path, "start_page": 2}), nil
		case 4:
			agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, call, ocr.ToolName), `"page":2`, "Last", `"finish_reason":"length"`)
		}
		return agenttest.ResidentTextStream("Reviewed"), nil
	}
	s.Model = language
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 5 || requests.Load() != 1 {
		t.Fatalf("model calls = %d, upstream calls = %d", len(language.Calls), requests.Load())
	}
	log, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(recognition.DocumentBillingKind)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var usage requestlog.Usage
	if json.Unmarshal(log.Usage, &usage) != nil || usage.Unit != "page" || usage.Quantity == nil || *usage.Quantity != 2 || log.Amount == nil || *log.Amount != "0.003" {
		t.Fatalf("unexpected OCR charge: %+v", log)
	}
}

func TestDocumentLimitsFollowSelectedChannel(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, docFixture)
	}))
	defer server.Close()
	channel := toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: server.URL,
		Limits: runtimesettings.ToolLimits{OCRPages: 1, OCRTimeout: 20 * time.Minute}}
	agenttest.EnablePaidTool(t, s, channel)
	if err := s.Blobs.Write(ctx, "one", "/scan.png", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	if _, _, err := s.Tools.PrepareTools(ctx, &j); err != nil {
		t.Fatal(err)
	}
	ocrTool := j.Documents.Tool(agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd})
	if info := ocrTool.Info(); info.Timeout != channel.Limits.OCRTimeout || !strings.Contains(info.Description, "Maximum pages per batch: 1.") {
		t.Fatalf("unexpected OCR limits: %+v", info)
	}
	check := func(more bool, requests int32) {
		t.Helper()
		result, err := ocrTool.Run(ctx, model.ToolCall{Name: ocr.ToolName, Input: `{"path":"scan.png"}`})
		if err != nil || result.IsError || !strings.Contains(result.Content, "First") ||
			strings.Contains(result.Content, "next_page") != more || strings.Contains(result.Content, "Last") == more || calls.Load() != requests {
			t.Fatalf("OCR: %s, calls=%d err=%v", result.Content, calls.Load(), err)
		}
	}
	check(true, 1)
	channel.Limits = runtimesettings.ToolLimits{}
	agenttest.EnablePaidTool(t, s, channel)
	check(false, 2)
	check(false, 2)
}

func TestDocumentCanceledAfterUploadStillSettles(t *testing.T) {
	ctx := t.Context()
	uploaded, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if requests.Add(1) == 1 {
			close(uploaded)
			<-release
		}
		io.WriteString(w, docFixture)
	}))
	defer upstream.Close()
	s := agenttest.New(t)
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: upstream.URL, Price: "1.5"})
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	write := func(data string, overwrite bool) {
		t.Helper()
		if err := s.Blobs.Write(ctx, "one", "/scan.pdf", []byte(data), 0600, false, overwrite); err != nil {
			t.Fatal(err)
		}
	}
	write("fixture", false)
	cache := recognition.NewDocumentSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	in := ocr.Input{Path: "scan.pdf", Purpose: ocr.Text}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := cache.Read(work, files, in)
		done <- err
	}()
	select {
	case <-uploaded:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("OCR upload did not complete")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled reader = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("reader waited for detached OCR settlement")
	}
	close(release)
	check := func(want int32) {
		t.Helper()
		pages, _, err := cache.Read(ctx, files, in)
		if err != nil || len(pages) != 2 || requests.Load() != want {
			t.Fatalf("OCR requests = %d, want %d: %+v, %v", requests.Load(), want, pages, err)
		}
	}
	check(1)
	row, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(recognition.DocumentBillingKind)).Only(ctx)
	if err != nil || row.Amount == nil || *row.Amount != "0.003" {
		t.Fatalf("background OCR = %+v, %v", row, err)
	}
	in.Purpose = ocr.Layout
	check(2)
	write("different", true)
	check(3)
	c, err := s.ToolChannels.Resolve(ctx, "one", toolchannel.Document)
	if err != nil {
		t.Fatal(err)
	}
	c.Enabled = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{Identity: "fixture"}, c, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cache.Read(ctx, files, in); !errors.Is(err, toolchannel.ErrUnavailable) {
		t.Fatalf("cached document remained available after disabling channel: %v", err)
	}
}

func TestDocumentFailedResponseRetriesWithoutCharge(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, `{"error":{"message":"document unavailable"}}`)
			return
		}
		io.WriteString(w, docFixture)
	}))
	defer server.Close()
	s := agenttest.New(t)
	ctx := t.Context()
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: server.URL, Price: "1.5"})
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	if err := s.Blobs.Write(ctx, "one", "/scan.png", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	cache := recognition.NewDocumentSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	in := ocr.Input{Path: "scan.png", Purpose: ocr.Text}
	if _, _, err := cache.Read(ctx, files, in); err == nil || !strings.Contains(err.Error(), "document unavailable") {
		t.Fatalf("expected OCR error, got: %v", err)
	}
	if _, _, err := cache.Read(ctx, files, in); err != nil {
		t.Fatal(err)
	}
	logs, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(recognition.DocumentBillingKind)).Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 2 || logs[0].State != "failed" || logs[0].Amount != nil || logs[1].Amount == nil || *logs[1].Amount != "0.003" {
		t.Fatalf("retry logs = %+v, %v", logs, err)
	}
}
