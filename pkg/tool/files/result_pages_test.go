package files

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/internal/tooltest"
)

func TestReadOutputReconstructsUTF8AcrossPageSizeChanges(t *testing.T) {
	text := strings.Repeat("中文😺", 120000) + "\n"
	store := tooltest.Store{}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 65537})
	page, err := core.PageOutput(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	ctx = core.WithToolLimits(ctx, core.ToolLimits{Store: store, OutputBytes: 123457})
	read := new(Files).Read()
	var body strings.Builder
	for {
		if !utf8.ValidString(page) {
			t.Fatal("invalid UTF-8")
		}
		part, marker, more := strings.Cut(page, "\n[bytes ")
		body.WriteString(part)
		if !more {
			break
		}
		_, cursor, ok := strings.Cut(marker, "read ")
		if !ok {
			t.Fatal("missing continuation")
		}
		result, err := read.Run(ctx, model.ToolCall{Input: strings.TrimSuffix(cursor, "]")})
		if err != nil || result.IsError || len(part) == 0 {
			t.Fatalf("page at %d: %v", body.Len(), err)
		}
		page = result.Content
	}
	if body.String() != text || len(store) != 1 {
		t.Fatalf("reconstructed %d of %d bytes, %d stored results", body.Len(), len(text), len(store))
	}
	invalid, err := read.Run(ctx, model.ToolCall{Input: `{"ref":"0","byte_offset":1}`})
	if err != nil || !invalid.IsError {
		t.Fatal("accepted an offset inside a Unicode scalar")
	}
}

func TestLargeFileAndInstructionsAtPageBoundary(t *testing.T) {
	storage := memory.New()
	files := New(storage)
	files.InstructionsSource = func(context.Context, fs.Path) (string, error) { return "Follow the build rules.", nil }
	ctx := t.Context()
	for _, text := range []string{strings.Repeat("x", 512<<10), strings.Repeat("x", 512<<10-1) + "界" + strings.Repeat("y", 8<<20) + "尾\n"} {
		if _, err := storage.WriteFile(ctx, "/text", []byte(text), fs.WriteOptions{Overwrite: true}); err != nil {
			t.Fatal(err)
		}
		read := files.Read()
		var body strings.Builder
		for {
			result, err := read.Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"path":"/text","byte_offset":%d}`, body.Len())})
			if err != nil || result.IsError {
				t.Fatalf("read at byte %d: %v", body.Len(), err)
			}
			page, rules, ok := strings.Cut(result.Content, "\n\nApplicable project instructions:\n")
			if !ok || rules != "Follow the build rules." || !utf8.ValidString(page) {
				t.Fatal("missing instructions or broken character")
			}
			chunk, marker, more := strings.Cut(page, "\n[bytes ")
			if result.ScriptValue != chunk || !strings.Contains(result.ScriptDiagnostic, rules) {
				t.Fatal("incorrect script value or missing rules")
			}
			body.WriteString(chunk)
			if !more {
				break
			}
			if chunk == "" || !strings.Contains(marker, fmt.Sprintf("byte_offset=%d]", body.Len())) {
				t.Fatal(marker)
			}
		}
		if body.String() != text {
			t.Fatalf("read %d of %d bytes", body.Len(), len(text))
		}
	}
}

func TestSearchAndListResumeAfterSparseMatch(t *testing.T) {
	store := memory.New()
	for i := range 12 {
		name := fmt.Sprintf("/%02d.txt", i)
		if i >= 10 {
			name += ".go"
		}
		if _, err := store.WriteFile(t.Context(), fs.Path(name), []byte("needle\n"), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	files := New(store)
	for _, tc := range []struct {
		item                toolapi.Tool
		params, first, next string
	}{
		{files.List(), `"path":"/"`, "00.txt", "01.txt"},
		{files.Glob(), `"pattern":"*.go"`, "10.txt.go", "11.txt.go"},
		{files.Grep(), `"query":"needle","include":["*.go"]`, "10.txt.go", "11.txt.go"},
	} {
		for offset, want := range []string{tc.first, tc.next} {
			result, err := tc.item.Run(t.Context(), model.ToolCall{Input: fmt.Sprintf(`{%s,"limit":1,"offset":%d}`, tc.params, offset)})
			if err != nil || result.IsError || !strings.Contains(result.Content, want) || offset == 0 && !strings.Contains(result.Content, "offset=1") {
				t.Fatalf("%s: %s, %v", tc.item.Info().Name, result.Content, err)
			}
		}
	}
}

func TestReadByteOffsetAndLimitAtPageBoundary(t *testing.T) {
	storage := memory.New()
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{OutputBytes: 4})
	if _, err := storage.WriteFile(ctx, "/file", []byte("x1234\nrest"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	read := New(storage).Read()
	page, err := read.Run(ctx, model.ToolCall{Input: `{"path":"/file","byte_offset":1,"limit":1}`})
	if err != nil || page.ScriptValue != "1234" || !strings.Contains(page.ScriptDiagnostic, "byte_offset=5]") {
		t.Fatalf("read: %+v %v", page, err)
	}
}

func TestReadOffsetPastLargeLine(t *testing.T) {
	ctx := t.Context()
	storage := memory.New()
	text := strings.Repeat("x", 32<<20) + "\nlast line\n"
	if _, err := storage.WriteFile(ctx, "/large", []byte(text), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	result, err := New(storage).Read().Run(ctx, model.ToolCall{Input: `{"path":"/large","offset":2}`})
	if err != nil || result.IsError || result.Content != "last line\n" {
		t.Fatalf("read offset: %.200s, %v", result.Content, err)
	}
}
