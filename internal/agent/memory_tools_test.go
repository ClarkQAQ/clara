package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
)

func TestAgentLongTermMemoryUsesAccountFileTools(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	index := s.Blobs.Scope(blob.Index)
	for i := range 25 {
		name := fmt.Sprintf("/客户资料/note-%02d.md", i)
		body := "---\ntype: Memory\ntitle: 客户笔记\n---\n关键词满堂彩"
		if err := index.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Write(ctx, "two", "/客户资料/foreign.md", []byte("关键词满堂彩"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	tools, _ := s.assembleTools(job{account: "one", kind: "ordinary"})
	call := func(name string, input map[string]any) (string, bool) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := knowledgeFixtureTool(t, tools, name).Run(ctx, model.ToolCall{ID: name, Name: name, Input: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content, result.IsError
	}
	const directory = "/mnt/index/客户资料"
	body, failed := call("list", map[string]any{"path": directory})
	if failed || !strings.Contains(body, "note-00.md") {
		t.Fatalf("memory directory listing: %s", body)
	}
	stat, failed := call("stat", map[string]any{"path": directory})
	var info struct {
		Kind         string
		MetaRevision int64 `json:"meta_revision"`
	}
	if err := json.Unmarshal([]byte(stat), &info); err != nil || failed || info.Kind != "directory" {
		t.Fatalf("memory directory stat: %s, %v", stat, err)
	}
	meta := map[string]any{"path": directory, "meta": map[string]any{"title": "团队资料"}, "base_revision": info.MetaRevision}
	changed, failed := call("set_meta", meta)
	if failed || !strings.Contains(changed, "团队资料") {
		t.Fatalf("update directory metadata: %s", changed)
	}
	if _, failed := call("set_meta", meta); !failed {
		t.Fatal("stale metadata revision was accepted")
	}
	search := map[string]any{"query": "满堂彩", "path": directory}
	seen := make(map[string]bool)
	for pageNumber := 0; ; pageNumber++ {
		if pageNumber > 3 {
			t.Fatal("search cursor did not advance")
		}
		body, failed := call("search", search)
		var page struct {
			Hits       []struct{ Path string }
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil || failed || len(page.Hits) == 0 {
			t.Fatalf("search page: %s, %v", body, err)
		}
		for _, hit := range page.Hits {
			if seen[hit.Path] || !strings.HasPrefix(hit.Path, "local:///mnt/index/") || strings.Contains(hit.Path, "foreign.md") {
				t.Fatalf("unexpected search hit %q", hit.Path)
			}
			seen[hit.Path] = true
		}
		if page.NextCursor == "" {
			break
		}
		search["cursor"] = page.NextCursor
	}
	if len(seen) != 25 {
		t.Fatalf("expected 25 documents, got %d", len(seen))
	}
}
