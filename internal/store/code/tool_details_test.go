package code

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestStoredToolDetailsAcrossPreviewBoundaries(t *testing.T) {
	store := New(t.TempDir(), Meta{})
	for _, size := range []int{16 << 10, 16<<10 + 1} {
		input := `{"path":"` + strings.Repeat("a", size-len(`{"path":""}`)) + `"}`
		output := strings.Repeat("x", size)
		call := model.ToolCallContent{ToolName: "read", ToolCallID: "file", Input: input}
		a := NewToolActivity(call, time.Now())
		store.SaveToolArguments(&a, input)
		result := model.ToolResultContent{Result: model.ToolResultOutputContentText{Text: output}}
		a = a.WithResult(result, time.Now())
		store.SaveToolResult(&a, result)
		if (a.ArgumentsRef != "") != (size > 16<<10) || (a.OutputRef != "") != (size > 16<<10) {
			t.Fatalf("unexpected storage for %d bytes", size)
		}
		if preview := DisplayToolActivity(store.home, a, false); preview != a {
			t.Fatal("ordinary preview changed")
		}
		check := func(a ToolActivity) {
			t.Helper()
			full := DisplayToolActivity(store.home, a, true)
			if full.Arguments != input || full.Output != output || full.OutputBytes != int64(size) || full.Omitted != 0 || full.OutputIncomplete {
				t.Fatalf("lost %d-byte result or input", size)
			}
		}
		check(a)
		turn := Turn{Bytes: maxDisplayBytes}
		event, _ := json.Marshal(a)
		turn.collectStored([]core.Event{{Sequence: 1, Kind: "tool.activity", Data: event}}, store)
		clipped := *turn.Cells[0].Tool
		if clipped.Arguments == input || clipped.Output == output {
			t.Fatal("fixture did not exhaust the display budget")
		}
		check(clipped)
	}
}

func TestToolDetailsKeepTextAndErrorsVerbatim(t *testing.T) {
	store := New(t.TempDir(), Meta{})
	original := strings.Repeat("文本", 5000) + "end\r\n"
	for _, v := range []model.ToolResultOutputContent{
		model.ToolResultOutputContentText{Text: original},
		model.ToolResultOutputContentError{Error: errors.New(original)},
		model.ToolResultOutputContentMedia{Text: original, MediaType: "image/png", Data: "image"},
	} {
		result := model.ToolResultContent{Result: v}
		a := ToolActivity{Name: "read"}.WithResult(result, time.Now())
		store.SaveToolResult(&a, result)
		full := DisplayToolActivity(store.home, a, true)
		if full.Output+full.Error != original || full.OutputIncomplete || full.Omitted != 0 {
			t.Fatalf("incomplete %T result", v)
		}
	}
	files, err := os.ReadDir(filepath.Join(store.home, "outputs"))
	if err != nil || len(files) != 1 {
		t.Fatalf("repeated data produced %d files: %v", len(files), err)
	}
}

func TestDisplayToolActivityRecoversRunningAndInterruptedOutput(t *testing.T) {
	store := New(t.TempDir(), Meta{})
	a := ToolActivity{Name: "shell", ID: "run:cmd", Status: "running"}
	body := strings.Repeat("行\n", 9000) + "last"
	if err := store.AppendCommandOutput(a.ID, 0, body); err != nil {
		t.Fatal(err)
	}
	a.AppendOutput(0, body)
	full := DisplayToolActivity(store.home, a, true)
	if full.Output != body || full.OutputIncomplete || full.OutputBytes != int64(len(body)) || a.Output == body {
		t.Fatal("did not recover live output from the append-only log")
	}
	a.Status = "cancelled"
	if stopped := DisplayToolActivity(store.home, a, true); stopped.Output != body || !stopped.OutputIncomplete {
		t.Fatal("interrupted output must remain readable and marked incomplete")
	}
	store.FinishCommandOutput(a.ID)
	if missing := DisplayToolActivity(store.home, a, true); missing.Output != a.Output || !missing.OutputIncomplete {
		t.Fatal("missing log discarded the available preview")
	}
}

func TestDisplayToolActivityFallsBackToPreviews(t *testing.T) {
	store := New(t.TempDir(), Meta{})
	for _, a := range []ToolActivity{
		{Name: "read", Output: "older excerpt", Omitted: 1},
		{Name: "read", Output: "preview", OutputRef: strings.Repeat("0", 64)},
		{Name: "read", Error: "error excerpt", ErrorRef: "missing"},
		{Name: "codemode", Arguments: `{"code":"cut`},
		{Name: "codemode", Arguments: "partial", ArgumentsRef: "missing"},
		{Name: "shell", OutputKnown: true, Output: "tail", OutputBytes: 1024},
	} {
		full := DisplayToolActivity(store.home, a, true)
		if !full.OutputIncomplete || full.Arguments != a.Arguments || full.Output != a.Output || full.Error != a.Error {
			t.Fatalf("lost preview for %+v", a)
		}
	}
	if err := os.WriteFile(filepath.Join(store.home, "outputs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	result := model.ToolResultContent{Result: model.ToolResultOutputContentText{Text: strings.Repeat("long", 5000)}}
	a := ToolActivity{Name: "read"}.WithResult(result, time.Now())
	store.SaveToolResult(&a, result)
	if got := DisplayToolActivity(store.home, a, true); !got.OutputIncomplete || got.OutputSaveError == "" || got.Output != a.Output {
		t.Fatal("output save failure was silently treated as a complete result")
	}
}
