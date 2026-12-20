package tool_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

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

func TestSearchAndHashlineExamplesExecute(t *testing.T) {
	storage := memory.New()
	for _, name := range []fs.Path{"/internal/main.go", "/main.go"} {
		if _, err := storage.WriteFile(t.Context(), name, []byte("package old\n// cursorPosition\n"), fs.WriteOptions{CreateDirs: true}); err != nil {
			t.Fatal(err)
		}
	}
	files := toolapi.NewFiles(storage, nil)
	glob := callTool(t, files.Glob(), map[string]any{"path": "/", "pattern": "**/*.go"})
	grep := callTool(t, files.Grep(), map[string]any{"path": "/internal", "query": "cursorPosition", "include": []string{"*.go"}})
	if glob.IsError || grep.IsError || !strings.Contains(glob.Content, "/main.go") || !strings.Contains(grep.Content, "/internal/main.go:2:") {
		t.Fatalf("examples: %s %s", glob.Content, grep.Content)
	}
	read := callTool(t, files.Read(), map[string]any{"path": "/main.go", "anchored": true})
	header, _, _ := strings.Cut(read.Content, "\n")
	edit := callTool(t, files.Edit(), map[string]any{"input": header + "\nPUT 1.=1:\n+package main"})
	if read.IsError || edit.IsError {
		t.Fatalf("anchored example: %s %s", read.Content, edit.Content)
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

func TestHashlineDeletionSyntaxAndStaleTag(t *testing.T) {
	const path = "/main.go"
	storage := memory.New()
	if _, err := storage.WriteFile(t.Context(), path, []byte("package main\n// remove me\n// keep me\n"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	files := toolapi.NewFiles(storage, nil)
	readLine := func(line int) string {
		t.Helper()
		read := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true, "offset": line, "limit": 1})
		header, _, _ := strings.Cut(read.Content, "\n")
		if read.IsError || !strings.HasPrefix(header, "["+path+"#") {
			t.Fatalf("expected snapshot header, got %q", read.Content)
		}
		return header
	}
	header := readLine(2)
	edit := func(operation string) model.ToolResponse {
		return callTool(t, files.Edit(), map[string]any{"input": header + "\n" + operation})
	}
	assertError := func(operation, hint string) {
		t.Helper()
		result := edit(operation)
		if !result.IsError || !strings.Contains(result.Content, hint) {
			t.Fatalf("%q: expected error with %q, got %+v", operation, hint, result)
		}
	}

	assertError("CUT 2", "Use CUT 12.=12")
	assertError("CUT 2.=2:", "no colon or body")
	assertError("PUT 2.=2:", "use a lone + for a blank line")
	if result := edit("CUT 2.=2"); result.IsError {
		t.Fatal(result.Content)
	}
	stale := edit("CUT 2.=2")
	if !stale.IsError || !strings.Contains(stale.Content, "\n2:// keep me") {
		t.Fatalf("stale deletion did not return the current line: %q", stale.Content)
	}
	body, err := storage.ReadFile(t.Context(), path, 100)
	if err != nil || string(body) != "package main\n// keep me\n" {
		t.Fatalf("unexpected file after deletion: %q, %v", body, err)
	}
}

func hashlineHeader(t *testing.T, result model.ToolResponse, path fs.Path) string {
	t.Helper()
	prefix := "[" + path.String() + "#"
	for row := range strings.SplitSeq(result.Content, "\n") {
		if strings.HasPrefix(row, prefix) && strings.HasSuffix(row, "]") && len(row) == len(prefix)+5 {
			return row
		}
	}
	t.Fatalf("no anchor for %s in %q", path, result.Content)
	return ""
}

func TestHashlineRefreshesUnusableAnchors(t *testing.T) {
	const path fs.Path = "/target"
	const source = "\ufeffone\r\ntwo\rthree\n"
	for _, reason := range []string{"unseen", "evicted", "external change"} {
		t.Run(reason, func(t *testing.T) {
			storage := memory.New()
			files := toolapi.NewFiles(storage, nil)
			if _, err := storage.WriteFile(t.Context(), path, []byte(source), fs.WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			offset := 2
			if reason == "unseen" {
				offset = 1
			}
			initial := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true, "offset": offset, "limit": 1})
			if row := []string{"\n1:one", "\n2:two"}[offset-1]; initial.IsError || !strings.HasSuffix(initial.Content, row) {
				t.Fatalf("expected a normalized anchored row, got %q", initial.Content)
			}
			header := hashlineHeader(t, initial, path)
			current := source
			wantRow := "\n2:two"
			switch reason {
			case "evicted":
				for index := range 300 {
					files.Store().Record(fmt.Sprintf("/recent-%d", index), "other text\n", nil)
				}
			case "external change":
				current = "one\nchanged externally\nthree\n"
				wantRow = "\n2:changed externally"
				if _, err := storage.WriteFile(t.Context(), path, []byte(current), fs.WriteOptions{Overwrite: true}); err != nil {
					t.Fatal(err)
				}
			}
			const operation = "\nPUT 2.=2:\n+replacement"
			failed := callTool(t, files.Edit(), map[string]any{"input": header + operation})
			if !failed.IsError || !strings.Contains(failed.Content, wantRow) {
				t.Fatalf("expected failure with current line anchor, got %q", failed.Content)
			}
			if body, err := storage.ReadFile(t.Context(), path, 100); err != nil || string(body) != current {
				t.Fatalf("failed edit wrote %q, %v", body, err)
			}
			retry := callTool(t, files.Edit(), map[string]any{"input": hashlineHeader(t, failed, path) + operation})
			if retry.IsError || !strings.Contains(retry.Content, "\n2:replacement") {
				t.Fatalf("retry with current anchor failed: %q", retry.Content)
			}
		})
	}
}

func TestHashlinePreviewGrantsAnchorsOnlyForCompleteRows(t *testing.T) {
	const path fs.Path = "/target"
	for _, test := range []struct {
		name, body string
		hiddenLine int
	}{
		{name: "rows", body: strings.Repeat("\n+new row", 101), hiddenLine: 101},
		{name: "bytes", body: "\n+new row\n+" + strings.Repeat("x", 40<<10), hiddenLine: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := memory.New()
			if _, err := storage.WriteFile(t.Context(), path, []byte("source\n"), fs.WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			files := toolapi.NewFiles(storage, nil)
			initial := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true})
			header := hashlineHeader(t, initial, path)
			applied := callTool(t, files.Edit(), map[string]any{"input": header + "\nPUT 1.=1:" + test.body})
			if applied.IsError || !strings.Contains(applied.Content, "\n1:new row") {
				t.Fatalf("expected the first edited row, got %.200q", applied.Content)
			}
			var rows, size int
			for row := range strings.SplitSeq(applied.Content, "\n") {
				prefix, _, _ := strings.Cut(row, ":")
				if number, err := strconv.Atoi(prefix); err == nil {
					rows++
					size += len(row) + 1
					if number == test.hiddenLine {
						t.Fatalf("hidden line %d was emitted", number)
					}
				}
			}
			if rows > 80 || size > 32<<10 {
				t.Fatalf("preview contains %d rows and %d bytes", rows, size)
			}
			cut := fmt.Sprintf("\nCUT %d.=%d", test.hiddenLine, test.hiddenLine)
			failed := callTool(t, files.Edit(), map[string]any{"input": hashlineHeader(t, applied, path) + cut})
			if !failed.IsError || !strings.Contains(failed.Content, "not visible") {
				t.Fatalf("unshown row was accepted: %.200q", failed.Content)
			}
		})
	}
}

func TestHashlineReusesShiftedAnchorsOutsidePreview(t *testing.T) {
	const path fs.Path = "/target"
	storage := memory.New()
	source := "first\n" + strings.Repeat("middle\n", 20) + "last\n"
	if _, err := storage.WriteFile(t.Context(), path, []byte(source), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	files := toolapi.NewFiles(storage, nil)
	first := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true, "offset": 1, "limit": 1})
	last := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true, "offset": 22, "limit": 1})
	header := hashlineHeader(t, first, path)
	if hashlineHeader(t, last, path) != header {
		t.Fatal("reads of the same version should merge their visible lines")
	}
	insert := callTool(t, files.Edit(), map[string]any{"input": header + "\nPUT >1:\n+added"})
	if insert.IsError || strings.Contains(insert.Content, "\n23:last") {
		t.Fatalf("last line was expected outside the edit preview: %q", insert.Content)
	}
	apply := callTool(t, files.Edit(), map[string]any{"input": hashlineHeader(t, insert, path) + "\nPUT 23.=23:\n+updated \t"})
	if apply.IsError || !strings.Contains(apply.Content+"\n", "\n23:updated \t\n") {
		t.Fatalf("previously read line could not be edited at its shifted number: %q", apply.Content)
	}
}

type failingHashlineFS struct {
	fs.FS
	path fs.Path
}

func (f failingHashlineFS) WriteFile(ctx context.Context, path fs.Path, data []byte, opts fs.WriteOptions) (fs.Entry, error) {
	if path == f.path {
		return fs.Entry{}, errors.New("fixture write failure")
	}
	return f.FS.WriteFile(ctx, path, data, opts)
}

func TestHashlinePartialWritePublishesLandedAnchors(t *testing.T) {
	const first, second fs.Path = "/first", "/second"
	storage := memory.New()
	files := toolapi.NewFiles(failingHashlineFS{FS: storage, path: second}, nil)
	var sections []string
	for _, path := range []fs.Path{first, second} {
		if _, err := storage.WriteFile(t.Context(), path, []byte("original\n"), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		read := callTool(t, files.Read(), map[string]any{"path": path, "anchored": true})
		sections = append(sections, hashlineHeader(t, read, path)+"\nPUT 1.=1:\n+landed")
	}
	result := callTool(t, files.Edit(), map[string]any{"input": strings.Join(sections, "\n")})
	if !result.IsError || !strings.Contains(result.Content, "1 earlier file(s) landed") || !strings.Contains(result.Content, "\n1:landed") || strings.Contains(result.Content, "[/second#") {
		t.Fatalf("expected only the landed anchor with the error, got %q", result.Content)
	}
	if body, err := storage.ReadFile(t.Context(), second, 100); err != nil || string(body) != "original\n" {
		t.Fatalf("failed file contains %q, %v", body, err)
	}
	retry := callTool(t, files.Edit(), map[string]any{"input": hashlineHeader(t, result, first) + "\nPUT 1.=1:\n+next"})
	if retry.IsError || !strings.Contains(retry.Content, "\n1:next") {
		t.Fatalf("landed file's anchor cannot be reused: %q", retry.Content)
	}
}

func TestCommandUnitsAndStrictArguments(t *testing.T) {
	commands := toolapi.NewCommands(toolapi.NewLocal())
	defer commands.Close()
	wrong := callTool(t, commands.ExecCommand(), map[string]any{"command": "exit 0", "yield_seconds": 1})
	if !wrong.IsError || !strings.Contains(wrong.Content, "exec_command: invalid arguments") || !strings.Contains(wrong.Content, "yield_time_ms") {
		t.Fatal(wrong.Content)
	}
	run := callTool(t, commands.ExecCommand(), map[string]any{"command": "sleep 1.2; printf example-ok", "yield_time_ms": 1000, "timeout_seconds": 120})
	if run.IsError || !strings.HasPrefix(run.Content, "session_id: ") {
		t.Fatal(run.Content)
	}
	first, _, _ := strings.Cut(run.Content, "\n")
	id := strings.TrimPrefix(first, "session_id: ")
	poll := callTool(t, commands.WriteStdin(), map[string]any{"session_id": id, "yield_time_ms": 1000})
	if poll.IsError || !strings.Contains(poll.Content, "example-ok") {
		t.Fatal(poll.Content)
	}
	completed := callTool(t, commands.WriteStdin(), map[string]any{"session_id": id, "yield_time_ms": 1000})
	if !completed.IsError || !strings.Contains(completed.Content, "completed") {
		t.Fatal(completed.Content)
	}
}

func TestGrepMatchesPastOldFileAndLineLimits(t *testing.T) {
	storage := memory.New()
	if _, err := storage.WriteFile(t.Context(), "/large", []byte(strings.Repeat("a", (8<<20)-2)+"needle尾\nneedle2"), fs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	result := callTool(t, toolapi.NewFiles(storage, nil).Grep(), map[string]any{"query": "needle"})
	if result.IsError || !strings.HasSuffix(result.Content, "needle尾\n/large:2:needle2") || strings.Contains(result.Content, "Search incomplete") {
		t.Fatal(result.Content)
	}
}
