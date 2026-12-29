package ocr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDeepSeekRecognize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/tools/ocr" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Error(err)
			return
		}
		if len(r.MultipartForm.Value) != 1 || r.FormValue("purpose") != Layout || len(r.MultipartForm.File) != 1 {
			t.Errorf("unexpected multipart fields: %+v", r.MultipartForm)
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || header.Filename != "报告.docx" || string(data) != "docx fixture" {
			t.Errorf("unexpected file: %q, %q, %v", header.Filename, data, err)
		}
		io.WriteString(w, "\n\n")
		w.(http.Flusher).Flush()
		io.WriteString(w, `{"object":"ocr.result","page_count":2,"pages":[{"index":0,"text":"<｜ref｜>Title","finish_reason":"stop"},{"index":1,"text":"Partial","finish_reason":"length"}],"usage":{"total_tokens":314}}`)
	}))
	defer server.Close()
	provider, err := New("deepseek", server.URL+"/v1/", "secret")
	if err != nil {
		t.Fatal(err)
	}
	pages, err := provider.Recognize(t.Context(), Request{Name: "报告.docx", Purpose: Layout, Data: []byte("docx fixture")})
	if err != nil || len(pages) != 2 || pages[0].Text != "<｜ref｜>Title" || pages[1].FinishReason != "length" {
		t.Fatalf("unexpected OCR result: %+v, %v", pages, err)
	}
}

func TestDeepSeekRejectsBadResults(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{400, `{"error":{"message":"bad file"}}`},
		{503, "busy"},
		{200, "\n" + `{"error":{"message":"secret: OCR did not finish in time"}}`},
		{200, `{"object":"ocr.result","page_count":2,"pages":[]}`},
		{200, `{"object":"ocr.result","page_count":1,"pages":[{"index":1,"text":"","finish_reason":"stop"}]}`},
		{200, `{"object":"ocr.result","page_count":1,"pages":[{"index":0,"text":"","finish_reason":"other"}]}`},
		{200, `{"object":"ocr.result"`},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		provider, err := New("deepseek", server.URL, "secret")
		if err != nil {
			t.Fatal(err)
		}
		pages, err := provider.Recognize(t.Context(), Request{Name: "file", Purpose: Text, Data: []byte("image")})
		server.Close()
		if err == nil || pages != nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("bad response %q gave %v, %v", tc.body, pages, err)
		}
	}
}

func TestDeepSeekOCRRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"object":"ocr.result","page_count":1,"pages":[{"index":0,"text":"ok","finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	provider, err := New("deepseek", server.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.Recognize(t.Context(), Request{Name: "doc.pdf", Purpose: Text, Data: []byte("file"), Timeout: time.Nanosecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected OCR deadline, got %v", err)
	}
}
