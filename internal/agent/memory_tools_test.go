package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clara/internal/blob"
	"clara/pkg/model"
)

func TestAgentLongTermMemoryUsesAccountFileTools(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	index := s.Blobs.Scope(blob.Space)
	for i := range 25 {
		name := fmt.Sprintf("/note-%02d.md", i)
		body := "---\ntype: memory\ntags: [\u5ba2\u6237\u7b14\u8bb0]\n---\n\u5173\u952e\u8bcd\u6ee1\u5802\u5f69"
		if err := index.Write(ctx, "one", name, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Write(ctx, "two", "/foreign.md", []byte("---\ntitle: \u5ba2\u6237\u7b14\u8bb0\n---\n\u5173\u952e\u8bcd\u6ee1\u5802\u5f69"), 0600, false, false); err != nil {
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
	const directory = "local:///mnt"
	const document = directory + "/note-00.md"
	body, failed := call("list", map[string]any{"path": directory})
	if failed || !strings.Contains(body, "/mnt/note-00.md\tfile\t") {
		t.Fatalf("memory directory listing: %s", body)
	}
	stat, failed := call("stat", map[string]any{"path": document})
	var info struct {
		Kind         string
		MetaRevision int64 `json:"meta_revision"`
	}
	if err := json.Unmarshal([]byte(stat), &info); err != nil || failed || info.Kind != "file" {
		t.Fatalf("memory document stat: %s, %v", stat, err)
	}
	meta := map[string]any{"path": document, "meta": map[string]any{"description": "\u56e2\u961f\u8d44\u6599"}, "base_revision": info.MetaRevision}
	changed, failed := call("set_meta", meta)
	if failed || !strings.Contains(changed, "\u56e2\u961f\u8d44\u6599") {
		t.Fatalf("update document metadata: %s", changed)
	}
	if _, failed := call("set_meta", meta); !failed {
		t.Fatal("stale metadata revision was accepted")
	}
	if body, failed := call("search", map[string]any{"query": "\u6ee1\u5802\u5f69", "path": directory}); failed || !strings.Contains(body, `"hits":[]`) {
		t.Fatalf("body-only search: %s", body)
	}
	search := map[string]any{"query": "\u5ba2\u6237\u7b14\u8bb0", "path": directory}
	seen := make(map[string]bool)
	pageSizes := []int{12, 12, 1}
	for pageNumber, size := range pageSizes {
		body, failed := call("search", search)
		var page struct {
			Hits       []struct{ Path string }
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil || failed || len(page.Hits) != size {
			t.Fatalf("search page %d: %s, %v", pageNumber+1, body, err)
		}
		for _, hit := range page.Hits {
			name, rooted := strings.CutPrefix(hit.Path, directory+"/")
			if seen[hit.Path] || !rooted || strings.Contains(name, "/") || name == "foreign.md" {
				t.Fatalf("unexpected search hit %q", hit.Path)
			}
			seen[hit.Path] = true
		}
		if hasMore := pageNumber < len(pageSizes)-1; (page.NextCursor != "") != hasMore {
			t.Fatalf("unexpected cursor after search page %d: %q", pageNumber+1, page.NextCursor)
		}
		if pageNumber == 0 {
			_, rejected := call("search", map[string]any{"query": "\u5173\u952e\u8bcd", "path": directory, "cursor": page.NextCursor})
			if !rejected {
				t.Fatal("search accepted a cursor for a different query")
			}
		}
		search["cursor"] = page.NextCursor
	}
	if len(seen) != 25 {
		t.Fatalf("expected 25 documents, got %d", len(seen))
	}
}
