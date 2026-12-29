package files_test

import (
	"os"
	"path/filepath"
	"testing"

	"clara/pkg/tool"
	filestool "clara/pkg/tool/files"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/internal/tooltest"
)

func TestFileToolsCreateAndTransferDirectories(t *testing.T) {
	files := filestool.New(memory.New())
	for _, step := range []struct {
		item  tool.Tool
		input map[string]any
		fail  bool
	}{
		{files.Mkdir(), map[string]any{"path": "/parent/child"}, true},
		{files.Mkdir(), map[string]any{"path": "/parent/child", "parents": true}, false},
		{files.Mkdir(), map[string]any{"path": "/parent/child"}, true},
		{files.Mkdir(), map[string]any{"path": "/parent/child", "parents": true}, false},
		{files.Copy(), map[string]any{"from": "/parent", "to": "/copy"}, false},
		{files.Move(), map[string]any{"from": "/parent", "to": "/copy"}, true},
		{files.Move(), map[string]any{"from": "/parent", "to": "/copy", "overwrite": true}, false},
		{files.Stat(), map[string]any{"path": "/copy/child"}, false},
		{files.Stat(), map[string]any{"path": "/parent/child"}, true},
	} {
		if result := tooltest.Call(t, step.item, step.input); result.IsError != step.fail {
			t.Fatalf("%s(%v) = %+v", step.item.Info().Name, step.input, result)
		}
	}
}

func TestTransferRequiresExplicitPaths(t *testing.T) {
	dir := t.TempDir()
	cwd := filepath.Join(dir, "working")
	if err := os.Mkdir(cwd, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "source"), 0755); err != nil {
		t.Fatal(err)
	}
	local, err := host.New(cwd)
	if err != nil {
		t.Fatal(err)
	}
	files := filestool.New(local)
	for _, item := range []tool.Tool{files.Copy(), files.Move()} {
		for _, empty := range []string{"", "file://", "file://localhost"} {
			for _, key := range []string{"from", "to"} {
				input := map[string]any{"from": "../source", "to": "../target", "overwrite": true}
				input[key] = empty
				result := tooltest.Call(t, item, input)
				if !result.IsError {
					t.Fatalf("%s(%v) accepted an empty path", item.Info().Name, input)
				}
			}
		}
	}
}
