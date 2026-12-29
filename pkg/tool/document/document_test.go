package document

import (
	"strings"
	"testing"

	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/internal/tooltest"
)

func TestOptionalDocumentRoundTrip(t *testing.T) {
	docs := New(memory.New())
	in := map[string]any{"path": "/example.docx", "content": "Example document"}
	if result := tooltest.Call(t, docs.Create(), in); result.IsError {
		t.Fatal(result.Content)
	}
	if result := tooltest.Call(t, docs.Create(), in); !result.IsError {
		t.Fatal("overwrote an existing document")
	}
	result := tooltest.Call(t, docs.Read(), map[string]string{"path": "/example.docx"})
	if result.IsError || !strings.Contains(result.Content, "Example document") {
		t.Fatal(result.Content)
	}
}
