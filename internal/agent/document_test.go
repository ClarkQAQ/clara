package agent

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

	"clara/internal/agentfs"
	"clara/internal/audit"
	logrow "clara/internal/db/ent/requestlog"
	"clara/internal/document"
	"clara/internal/requestlog"
	"clara/internal/runtimesettings"
	"clara/internal/testutil/toolfixture"
	"clara/internal/toolchannel"
	"clara/pkg/model"
)

const docFixture = `{"object":"ocr.result","page_count":2,"pages":[{"index":0,"text":"First","finish_reason":"stop"},{"index":1,"text":"Last","finish_reason":"length"}],"usage":{"total_tokens":800}}`

func enablePaidTool(t *testing.T, s *Service, ch toolchannel.Channel) {
	t.Helper()
	s.ToolChannels = toolfixture.Enable(t, s.DB, ch)
	if err := s.ToolChannels.Wallet.EnsureCurrency(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Account.UpdateOneID("one").SetBillingBalance("1").Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentRecognitionSharesPagesWithChild(t *testing.T) {
	ctx := t.Context()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.FormValue("purpose") != document.Text || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing default purpose or channel key")
		}
		io.WriteString(w, docFixture)
	}))
	defer upstream.Close()
	s := testService(t)
	enablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: upstream.URL, Price: "1.5", Limits: runtimesettings.ToolLimits{OCRPages: 1}})
	chat := ordinaryTest(t, s)
	if err := s.Blobs.Write(ctx, "one", "/scan.docx", []byte("test"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "Read my document", Paths: []string{"/scan.docx"}, Mode: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	path := submittedFilePath(t, s, sent.MessageID, 0)
	language := &inputImageCapture{modalities: []string{"text"}}
	language.reply = func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			if !promptTool(call, documentToolName) || promptTool(call, pdfReadToolName) {
				t.Fatal("OCR should work independently of vision")
			}
			requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), "Prefer document_ocr")
			return knowledgeFixtureCall(t, documentToolName, map[string]any{"path": path, "limit": 100}), nil
		case 2:
			requirePromptText(t, memoryToolResult(t, call, documentToolName), `"page_count":2`, `"page":1`, "First", `"next_page":2`)
			return knowledgeFixtureCall(t, "subagent_task", map[string]any{"task_name": "verify", "role": "researcher", "message": "Read the second page"}), nil
		case 3:
			if !promptTool(call, documentToolName) {
				t.Error("document tool missing from child")
			}
			return knowledgeFixtureCall(t, documentToolName, map[string]any{"path": path, "start_page": 2}), nil
		case 4:
			requirePromptText(t, memoryToolResult(t, call, documentToolName), `"page":2`, "Last", `"finish_reason":"length"`)
		}
		return residentTextStream("Reviewed"), nil
	}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 5 || requests.Load() != 1 {
		t.Fatalf("model calls = %d, upstream calls = %d", len(language.calls), requests.Load())
	}
	log, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(documentToolName)).Only(ctx)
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
	s := testService(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, docFixture)
	}))
	defer server.Close()
	channel := toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: server.URL,
		Limits: runtimesettings.ToolLimits{OCRPages: 1, OCRTimeout: 20 * time.Minute}}
	enablePaidTool(t, s, channel)
	if err := s.Blobs.Write(ctx, "one", "/scan.png", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	j := job{account: "one", kind: "ordinary"}
	if _, _, err := s.prepareTools(ctx, &j); err != nil {
		t.Fatal(err)
	}
	ocr := j.documents.tool(agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd})
	if info := ocr.Info(); info.Timeout != channel.Limits.OCRTimeout || !strings.Contains(info.Description, "Maximum pages per batch: 1.") {
		t.Fatalf("unexpected OCR limits: %+v", info)
	}
	check := func(more bool, requests int32) {
		t.Helper()
		result, err := ocr.Run(ctx, model.ToolCall{Name: documentToolName, Input: `{"path":"scan.png"}`})
		if err != nil || result.IsError || !strings.Contains(result.Content, "First") ||
			strings.Contains(result.Content, "next_page") != more || strings.Contains(result.Content, "Last") == more || calls.Load() != requests {
			t.Fatalf("OCR: %s, calls=%d err=%v", result.Content, calls.Load(), err)
		}
	}
	check(true, 1)
	channel.Limits = runtimesettings.ToolLimits{}
	enablePaidTool(t, s, channel)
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
	s := testService(t)
	enablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: upstream.URL, Price: "1.5"})
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	write := func(data string, overwrite bool) {
		t.Helper()
		if err := s.Blobs.Write(ctx, "one", "/scan.pdf", []byte(data), 0600, false, overwrite); err != nil {
			t.Fatal(err)
		}
	}
	write("fixture", false)
	cache := newDocumentSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	in := documentInput{Path: "scan.pdf", Purpose: document.Text}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := cache.read(work, files, in)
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
		pages, _, err := cache.read(ctx, files, in)
		if err != nil || len(pages) != 2 || requests.Load() != want {
			t.Fatalf("OCR requests = %d, want %d: %+v, %v", requests.Load(), want, pages, err)
		}
	}
	check(1)
	row, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(documentToolName)).Only(ctx)
	if err != nil || row.Amount == nil || *row.Amount != "0.003" {
		t.Fatalf("background OCR = %+v, %v", row, err)
	}
	in.Purpose = document.Layout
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
	if _, _, err := cache.read(ctx, files, in); !errors.Is(err, toolchannel.ErrUnavailable) {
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
	s := testService(t)
	ctx := t.Context()
	enablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Document, Provider: "deepseek", Endpoint: server.URL, Price: "1.5"})
	files := agentfs.Files{Store: s.Blobs, Account: "one", Cwd: agentfs.DefaultCwd}
	if err := s.Blobs.Write(ctx, "one", "/scan.png", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	cache := newDocumentSession(s.ToolChannels, "one", runtimesettings.ToolLimits{})
	in := documentInput{Path: "scan.png", Purpose: document.Text}
	if _, _, err := cache.read(ctx, files, in); err == nil || !strings.Contains(err.Error(), "document unavailable") {
		t.Fatalf("expected OCR error, got: %v", err)
	}
	if _, _, err := cache.read(ctx, files, in); err != nil {
		t.Fatal(err)
	}
	logs, err := s.DB.RequestLog.Query().Where(logrow.KindEQ(documentToolName)).Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 2 || logs[0].State != "failed" || logs[0].Amount != nil || logs[1].Amount == nil || *logs[1].Amount != "0.003" {
		t.Fatalf("retry logs = %+v, %v", logs, err)
	}
}
