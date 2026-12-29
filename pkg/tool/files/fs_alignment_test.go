package files_test

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"clara/pkg/tool"
	"clara/pkg/tool/document"
	filestool "clara/pkg/tool/files"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/internal/tooltest"
	"clara/pkg/tool/shell"
	webtool "clara/pkg/tool/web"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestSharedScriptResultSchemas(t *testing.T) {
	storage := memory.New()
	files := filestool.New(storage)
	items := append(files.All(), document.New(storage).All()...)
	web := webtool.NewSearch(nil)
	items = append(items, shell.New(nil), web.WebSearch(), web.Fetch())
	block := map[string]any{"type": "image", "data": "AA==", "mimeType": "image/png", "note": "example.png"}
	for _, item := range items {
		info := item.Info()
		var schema jsonschema.Schema
		if err := json.Unmarshal(info.OutputSchema, &schema); err != nil {
			t.Fatalf("%s schema: %v", info.Name, err)
		}
		validator, err := schema.Resolve(nil)
		if err != nil {
			t.Fatalf("%s schema: %v", info.Name, err)
		}
		results := []any{"text"}
		switch info.Name {
		case "read":
			if validator.Validate(block) == nil || string(info.OutputSchema) != string(tool.TextSchema()) {
				t.Fatalf("read must return only text: %s", info.OutputSchema)
			}
		case "view":
			results = []any{block}
		case "shell":
			results = []any{
				map[string]any{"output": "data", "exitCode": 0.0, "truncated": false},
				map[string]any{"output": "partial", "exitCode": 1.0, "truncated": true, "fullOutputPath": "ref"},
			}
		}
		for _, value := range results {
			if err := validator.Validate(value); err != nil {
				t.Errorf("%s result %v: %v", info.Name, value, err)
			}
		}
		if validator.Validate([]any{"a", "b"}) == nil {
			t.Errorf("%s should not declare an array result", info.Name)
		}
	}
}

func TestReadPositionConstraints(t *testing.T) {
	files := filestool.New(memory.New())
	if written := tooltest.Call(t, files.Write(), map[string]string{"path": "/file", "content": "α\nlast"}); written.IsError {
		t.Fatal(written.Content)
	}
	read := files.Read()
	for _, tc := range []struct {
		line, position int
		want, failure  string
	}{
		{2, 0, "last", ""},
		{0, 0, "α\nlast", ""},
		{0, 3, "last", ""},
		{2, 3, "", "offset and byte_offset cannot both be nonzero"},
		{2, -1, "", "minimum"},
		{0, 1, "", "UTF-8 character"},
		{0, 7, "", "end of file"},
		{0, 8, "", "end of file"},
	} {
		got := tooltest.Call(t, read, map[string]any{"path": "/file", "offset": tc.line, "byte_offset": tc.position})
		if tc.failure == "" {
			if got.IsError || got.ScriptValue != tc.want {
				t.Errorf("%+v: %+v", tc, got)
			}
		} else if !got.IsError || !strings.Contains(got.Content, "byte_offset") || !strings.Contains(got.Content, tc.failure) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	page := tooltest.Call(t, read, map[string]any{"path": "/file", "byte_offset": 3, "limit": 0})
	if page.IsError || page.ScriptValue != "" || !strings.Contains(page.ScriptDiagnostic, "byte_offset=3") {
		t.Fatalf("empty byte range: %+v", page)
	}
}

func TestEditMalformedPairsDoNotWrite(t *testing.T) {
	files := filestool.New(memory.New())
	if written := tooltest.Call(t, files.Write(), map[string]string{"path": "/file", "content": "first last"}); written.IsError {
		t.Fatal(written.Content)
	}
	for _, tc := range []struct {
		edits any
		want  string
	}{
		{"not an array", "edits must be an array"},
		{[]any{map[string]string{"oldText": "first", "newText": "one"}, map[string]string{"oldText": "last"}}, "edits[1]"},
	} {
		bad := tooltest.Call(t, files.Edit(), map[string]any{"path": "/file", "edits": tc.edits, "oldText": "first", "newText": "other"})
		if !bad.IsError || !strings.Contains(bad.Content, tc.want) {
			t.Fatalf("accepted malformed edit: %+v", bad)
		}
		got := tooltest.Call(t, files.Read(), map[string]any{"path": "/file"})
		if got.ScriptValue != "first last" {
			t.Fatalf("file changed: %+v", got)
		}
	}
}

func TestFileSearchTextAndPageConstraints(t *testing.T) {
	files := filestool.New(memory.New())
	for _, path := range []string{"/a.go", "/b.go"} {
		if written := tooltest.Call(t, files.Write(), map[string]string{"path": path, "content": "needle"}); written.IsError {
			t.Fatal(written.Content)
		}
	}
	for _, tc := range []struct {
		item tool.Tool
		args map[string]any
		want string
	}{
		{files.Glob(), map[string]any{"pattern": "**/*.go"}, "/a.go\n/b.go"},
		{files.Grep(), map[string]any{"query": "needle"}, "/a.go:1:needle\n/b.go:1:needle"},
		{files.List(), map[string]any{}, "/a.go\tfile\t6\n/b.go\tfile\t6"},
	} {
		tc.args["limit"] = 0
		got := tooltest.Call(t, tc.item, tc.args)
		if got.IsError || got.Content != tc.want {
			t.Errorf("%s output: %+v", tc.item.Info().Name, got)
		}
		for _, name := range []string{"offset", "limit"} {
			tc.args[name] = -1
			bad := tooltest.Call(t, tc.item, tc.args)
			if !bad.IsError || !strings.Contains(bad.Content, name) || !strings.Contains(bad.Content, "minimum") {
				t.Errorf("%s invalid %s: %+v", tc.item.Info().Name, name, bad)
			}
			delete(tc.args, name)
		}
	}
}

func TestFileToolsURIAndScriptValues(t *testing.T) {
	storage := memory.New()
	files := filestool.New(storage)
	for _, item := range []tool.Tool{files.Edit(), files.Write()} {
		if info := item.Info(); string(info.OutputSchema) != `{"type":"string"}` {
			t.Fatalf("unexpected %s script result schema %s", info.Name, info.OutputSchema)
		}
	}
	const path = "file:///a%20b%23file%3F%25"
	const written = "one\ntwo\nthree\nfour"
	write := tooltest.Call(t, files.Write(), map[string]string{"path": path, "content": written})
	if write.IsError {
		t.Fatal(write.Content)
	}
	for _, tc := range []struct {
		offset, limit float64
		want, note    string
	}{
		{1.5, 1.5, "one\ntwo", "2 more lines"},
		{0, -1, "one\ntwo\nthree", "1 more lines"},
		{2, 0, "", "3 more lines"},
		{2, 2, "two\nthree", "offset=4"},
		{3, 5, "three\nfour", ""},
	} {
		got := tooltest.Call(t, files.Read(), map[string]any{"path": path, "offset": tc.offset, "limit": tc.limit})
		if got.IsError || got.ScriptValue != tc.want || !strings.Contains(got.ScriptDiagnostic, tc.note) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	edit := tooltest.Call(t, files.Edit(), map[string]string{"path": path, "oldText": "three", "newText": "3"})
	if edit.IsError || edit.ScriptValue != edit.Content || !strings.Contains(edit.Metadata, `"firstChangedLine":3`) || !strings.Contains(edit.Metadata, `"patch":`) || !strings.Contains(edit.Metadata, `"diff":`) {
		t.Fatalf("edit: %+v", edit)
	}
	body, err := storage.ReadFile(t.Context(), "/a b#file?%", 0)
	if err != nil || string(body) != "one\ntwo\n3\nfour" {
		t.Fatalf("decoded path: %q, %v", body, err)
	}
}

func TestFileToolsPathVariantsForExistingFilesOnly(t *testing.T) {
	storage := memory.New()
	files := filestool.New(storage)
	const alternate = "/Capture 8.00\u202fPM.txt"
	const requested = "file:///Capture%208.00%20PM.txt"
	tooltest.Call(t, files.Write(), map[string]string{"path": alternate, "content": "existing"})
	read := tooltest.Call(t, files.Read(), map[string]string{"path": requested})
	edit := tooltest.Call(t, files.Edit(), map[string]string{"path": requested, "oldText": "existing", "newText": "edited"})
	write := tooltest.Call(t, files.Write(), map[string]string{"path": requested, "content": "new"})
	if read.ScriptValue != "existing" || edit.IsError || write.IsError {
		t.Fatalf("path variants: %+v %+v %+v", read, edit, write)
	}
	for name, want := range map[fs.Path]string{alternate: "edited", "/Capture 8.00 PM.txt": "new"} {
		actual, err := storage.ReadFile(t.Context(), name, 0)
		if err != nil || string(actual) != want {
			t.Errorf("%s: %s, %v", name, actual, err)
		}
	}
}

type changingReadFS struct {
	*memory.FS
	changes []string
}

func (f *changingReadFS) Open(ctx context.Context, path fs.Path) (io.ReadCloser, error) {
	file, err := f.FS.Open(ctx, path)
	if err != nil || path != "/file" || len(f.changes) == 0 {
		return file, err
	}
	next := f.changes[0]
	f.changes = f.changes[1:]
	if _, err := f.WriteFile(ctx, path, []byte(next), fs.WriteOptions{Overwrite: true}); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func TestReadRetriesReplacedSnapshotOnce(t *testing.T) {
	for _, tc := range []struct {
		changes []string
		body    string
		fail    bool
	}{
		{[]string{"new"}, "new", false},
		{[]string{"new", "n"}, "", true},
		{[]string{"original+appended"}, "original", false},
	} {
		storage := &changingReadFS{FS: memory.New(), changes: tc.changes}
		if _, err := storage.WriteFile(t.Context(), "/file", []byte("original"), fs.WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		read := tooltest.Call(t, filestool.New(storage).Read(), map[string]string{"path": "/file"})
		if read.IsError != tc.fail || tc.fail && !strings.Contains(read.Content, "changed") || !tc.fail && read.ScriptValue != tc.body {
			t.Errorf("%+v: %+v", tc, read)
		}
	}
}
