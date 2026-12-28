package tool_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"clara/pkg/tool"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
)

func TestFileToolsURIAndScriptValues(t *testing.T) {
	storage := memory.New()
	files := tool.NewFiles(storage)
	for _, item := range []tool.Tool{files.Edit(), files.Write()} {
		if info := item.Info(); string(info.OutputSchema) != `{"type":"string"}` {
			t.Fatalf("unexpected %s script result schema %s", info.Name, info.OutputSchema)
		}
	}
	const path = "file:///a%20b%23file%3F%25"
	const written = "one\ntwo\nthree\nfour"
	write := callTool(t, files.Write(), map[string]string{"path": path, "content": written})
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
		got := callTool(t, files.Read(), map[string]any{"path": path, "offset": tc.offset, "limit": tc.limit})
		if got.IsError || got.ScriptValue != tc.want || !strings.Contains(got.ScriptDiagnostic, tc.note) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	edit := callTool(t, files.Edit(), map[string]string{"path": path, "oldText": "three", "newText": "3"})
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
	files := tool.NewFiles(storage)
	const alternate = "/Capture 8.00\u202fPM.txt"
	const requested = "file:///Capture%208.00%20PM.txt"
	callTool(t, files.Write(), map[string]string{"path": alternate, "content": "existing"})
	read := callTool(t, files.Read(), map[string]string{"path": requested})
	edit := callTool(t, files.Edit(), map[string]string{"path": requested, "oldText": "existing", "newText": "edited"})
	write := callTool(t, files.Write(), map[string]string{"path": requested, "content": "new"})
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
		read := callTool(t, tool.NewFiles(storage).Read(), map[string]string{"path": "/file"})
		if read.IsError != tc.fail || tc.fail && !strings.Contains(read.Content, "changed") || !tc.fail && read.ScriptValue != tc.body {
			t.Errorf("%+v: %+v", tc, read)
		}
	}
}
