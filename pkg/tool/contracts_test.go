package tool_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
)

func callTool(t *testing.T, tool model.AgentTool, input any) model.ToolResponse {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Run(t.Context(), model.ToolCall{Input: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSearchAndEditExamplesExecute(t *testing.T) {
	storage := memory.New()
	for _, name := range []fs.Path{"/internal/main.go", "/main.go"} {
		if _, err := storage.WriteFile(t.Context(), name, []byte("package old\n// cursorPosition\n"), fs.WriteOptions{CreateDirs: true}); err != nil {
			t.Fatal(err)
		}
	}
	files := toolapi.NewFiles(storage)
	glob := callTool(t, files.Glob(), map[string]any{"path": "/", "pattern": "**/*.go"})
	grep := callTool(t, files.Grep(), map[string]any{"path": "/internal", "query": "cursorPosition", "include": []string{"*.go"}})
	if glob.IsError || grep.IsError || !strings.Contains(glob.Content, "/main.go") || !strings.Contains(grep.Content, "/internal/main.go:2:") {
		t.Fatalf("examples: %s %s", glob.Content, grep.Content)
	}
	read := callTool(t, files.Read(), map[string]any{"path": "/main.go"})
	edit := callTool(t, files.Edit(), map[string]any{"path": "/main.go", "edits": []map[string]string{{"oldText": "package old", "newText": "package main"}}})
	if read.IsError || read.Content != "package old\n// cursorPosition\n" || edit.IsError {
		t.Fatalf("file example: %s %s", read.Content, edit.Content)
	}
	body, err := storage.ReadFile(t.Context(), "/main.go", 100)
	if err != nil || !strings.HasPrefix(string(body), "package main\n") {
		t.Fatalf("edit not applied: %q %v", body, err)
	}
	bad := callTool(t, files.Grep(), map[string]any{"pattern": "cursorPosition"})
	if !bad.IsError || !strings.Contains(bad.Content, "grep: invalid arguments") || !strings.Contains(bad.Content, "query") || !strings.Contains(bad.Content, "Allowed fields:") {
		t.Fatal(bad.Content)
	}
	for _, input := range []string{"null", "[]", "42", "{"} {
		result, err := files.Grep().Run(t.Context(), model.ToolCall{Input: input})
		if err != nil || !result.IsError || !strings.Contains(result.Content, "grep: invalid arguments") {
			t.Fatalf("invalid %s: %+v %v", input, result, err)
		}
	}
}

func TestEditMatchesOriginalAndPreservesUntouchedLines(t *testing.T) {
	files := toolapi.NewFiles(memory.New())
	for _, tc := range []struct {
		original, want string
		edits          any
	}{
		{"\ufeffone\r\ntwo\nthree\r\n", "\ufefftwo\r\nlast\r\nthree\r\n", []any{map[string]string{"oldText": "two", "newText": "last"}, map[string]string{"oldText": "one", "newText": "two"}}},
		{"one\ntwo\r\nthree\r\n", "one\nthree\n", `{"oldText":"two\r\n","newText":""}`},
		{"“same”  \nA\u00a0Ｂ — ‘old’  \n“same”\t\n", "“same”  \nA B - new\n“same”\t\n", map[string]string{"oldText": "'old'", "newText": "new"}},
		{"keep\t\n“quoted” and abc\nＣＤ  \nend  ", "keep\t\none + two\nend  ", []any{map[string]string{"oldText": "\"quoted\"", "newText": "one"}, map[string]string{"oldText": " and abc\nCD\n", "newText": " + two\n"}}},
	} {
		written := callTool(t, files.Write(), map[string]string{"path": "/sub/file", "content": tc.original})
		if written.IsError {
			t.Fatal(written.Content)
		}
		result := callTool(t, files.Edit(), map[string]any{"path": "/sub/file", "edits": tc.edits})
		if result.IsError || !strings.Contains(result.Content, "Successfully replaced") {
			t.Fatal(result.Content)
		}
		for _, field := range []string{`"firstChangedLine":`, `"diff":`, `"patch":"--- /sub/file\n+++ /sub/file\n@@ `} {
			if !strings.Contains(result.Metadata, field) {
				t.Fatal(result.Metadata)
			}
		}
		read := callTool(t, files.Read(), map[string]string{"path": "/sub/file"})
		if read.Content != strings.TrimPrefix(tc.want, "\ufeff") {
			t.Errorf("got %q, want %q", read.Content, tc.want)
		}
	}
}

func TestEditRejectsInvalidBatchWithoutWriting(t *testing.T) {
	storage := memory.New()
	files := toolapi.NewFiles(storage)
	const original = "\ufefffirst, “x” or \"x\"\r\nlast\r\n"
	if _, err := storage.WriteFile(t.Context(), "/file", []byte(original), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		edits  string
		reason string
	}{
		{`[]`, "at least one"},
		{`[{"oldText":"first"}]`, "invalid arguments"},
		{`[{"oldText":"","newText":"x"}]`, "empty"},
		{`[{"oldText":"first","newText":"new"},{"oldText":"new","newText":"next"}]`, "could not find"},
		{`[{"oldText":"first","newText":"a"},{"oldText":"st,","newText":"b"}]`, "overlap"},
		{`[{"oldText":"\"x\"","newText":"a"}]`, "unique"},
		{`[{"oldText":"first","newText":"first"}]`, "no changes"},
	} {
		result, err := files.Edit().Run(t.Context(), model.ToolCall{Input: fmt.Sprintf(`{"path":"/file","edits":%s}`, test.edits)})
		if err != nil || !result.IsError || !strings.Contains(result.Content, test.reason) {
			t.Errorf("expected %s, got %+v, %v", test.reason, result, err)
		}
		body, err := storage.ReadFile(t.Context(), "/file", 100)
		if err != nil || string(body) != original {
			t.Fatalf("changed on error: %q %v", body, err)
		}
	}
	if r := callTool(t, files.Edit(), map[string]any{"path": "/file", "oldText": "first", "newText": "start", "edits": `[{"oldText":"last","newText":"end"}]`}); r.IsError {
		t.Fatal(r.Content)
	}
	body, err := storage.ReadFile(t.Context(), "/file", 100)
	if err != nil || string(body) != "\ufeffstart, “x” or \"x\"\r\nend\r\n" {
		t.Fatalf("top-level replacement and BOM: %q %v", body, err)
	}
}

func TestReadRedirectsImagesToView(t *testing.T) {
	storage := memory.New()
	files := toolapi.NewFiles(storage)
	path := "/Capture 1.00\u202fPM.png"
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []fs.Path{fs.Path(path), "/no-extension"} {
		if _, err := storage.WriteFile(t.Context(), name, data.Bytes(), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range []map[string]any{
		{"path": "/Capture 1.00 PM.png"},
		{"path": "/no-extension", "byte_offset": 12},
		{"path": "/no-extension", "offset": 2, "limit": 0},
	} {
		got := callTool(t, files.Read(), args)
		if !got.IsError || !strings.Contains(got.Content, "Use view") || len(got.Data) != 0 || got.ScriptValue != nil {
			t.Fatalf("read(%v): %+v", args, got)
		}
	}
	callTool(t, files.Write(), map[string]string{"path": "/text.png", "content": "BMP header notes"})
	if got := callTool(t, files.Read(), map[string]string{"path": "/text.png"}); got.ScriptValue != "BMP header notes" {
		t.Fatalf("misidentified text as an image: %+v", got)
	}
	files.ImageOptions.MaxDimension = 1
	view := callTool(t, files.View(), map[string]string{"path": "file:///Capture%201.00%20PM.png"})
	if view.IsError || view.MediaType != "image/png" || len(view.Data) == 0 || !strings.Contains(view.Content, path) || !strings.Contains(view.Content, "displayed 1x1, original 2x1") {
		t.Fatalf("unexpected view output: %s", view.Content)
	}
}

func TestReadSeparatesTextAndPagingDiagnostics(t *testing.T) {
	files := toolapi.NewFiles(memory.New())
	for _, text := range []string{"", "\ufeffa\nb\nc\n"} {
		write := callTool(t, files.Write(), map[string]string{"path": "/file", "content": text})
		if write.IsError {
			t.Fatal(write.Content)
		}
		full := callTool(t, files.Read(), map[string]string{"path": "/file"})
		if full.IsError || full.Content != strings.TrimPrefix(text, "\ufeff") || full.ScriptValue != full.Content || full.ScriptDiagnostic != "" {
			t.Fatalf("read: %+v", full)
		}
	}
	page := callTool(t, files.Read(), map[string]any{"path": "/file", "offset": 2, "limit": 1})
	if page.IsError || page.ScriptValue != "b" || !strings.Contains(page.ScriptDiagnostic, "offset=3") {
		t.Fatalf("page: %+v", page)
	}
	out := callTool(t, files.Read(), map[string]any{"path": "/file", "offset": 5})
	if !out.IsError || !strings.Contains(out.Content, "beyond") {
		t.Fatal(out.Content)
	}
}

func TestCommandDetachesAndCompletesOnce(t *testing.T) {
	commands := toolapi.NewCommands(toolapi.NewLocal())
	defer commands.Close()
	run, err := commands.Start(t.Context(), toolapi.Spec{Command: "sleep 1.2; printf example-ok", Timeout: 2 * time.Minute}, time.Second)
	if err != nil || run.IsError || run.Terminal.ID == "" {
		t.Fatalf("start: %+v %v", run, err)
	}
	poll, err := commands.Poll(t.Context(), run.Terminal.ID, "", time.Second)
	if err != nil || poll.IsError || poll.Terminal.Status != "succeeded" || !strings.Contains(poll.Content, "example-ok") {
		t.Fatalf("poll: %+v %v", poll, err)
	}
	completed, err := commands.Poll(t.Context(), run.Terminal.ID, "", time.Second)
	if err != nil || !completed.IsError || !strings.Contains(completed.Content, "completed") {
		t.Fatalf("second poll: %+v %v", completed, err)
	}
}

func TestGrepMatchesPastOldFileAndLineLimits(t *testing.T) {
	storage := memory.New()
	if _, err := storage.WriteFile(t.Context(), "/large", []byte(strings.Repeat("a", (8<<20)-2)+"needle尾\nneedle2"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	result := callTool(t, toolapi.NewFiles(storage).Grep(), map[string]any{"query": "needle"})
	if result.IsError || !strings.HasSuffix(result.Content, "needle尾\n/large:2:needle2") || strings.Contains(result.Content, "Search incomplete") {
		t.Fatal(result.Content)
	}
}

func TestConcurrentEditsUseLatestFile(t *testing.T) {
	storage := memory.New()
	var original, expected strings.Builder
	var wait sync.WaitGroup
	for i := range 16 {
		fmt.Fprintf(&original, "old-%02d\n", i)
		fmt.Fprintf(&expected, "new-%02d\n", i)
	}
	if _, err := storage.WriteFile(t.Context(), "/file", []byte(original.String()), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		wait.Go(func() {
			input := fmt.Sprintf(`{"path":"/file","edits":[{"oldText":"old-%02d","newText":"new-%02d"}]}`, i, i)
			r, err := toolapi.NewFiles(storage).Edit().Run(t.Context(), model.ToolCall{Input: input})
			if err != nil || r.IsError {
				t.Errorf("edit %d: %s %v", i, r.Content, err)
			}
		})
	}
	wait.Wait()
	if got, err := storage.ReadFile(t.Context(), "/file", 1000); err != nil || string(got) != expected.String() {
		t.Fatalf("lost update: %q, %v", got, err)
	}
}
