package prompting_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
)

func TestAgentLongTermMemoryUsesAccountFileTools(t *testing.T) {
	s := agenttest.New(t)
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
	tools, _ := s.Tools.Assemble(turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}})
	call := func(name string, input map[string]any) (string, bool) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := agenttest.KnowledgeFixtureTool(t, tools, name).Run(ctx, model.ToolCall{ID: name, Name: name, Input: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		return result.Content, result.IsError
	}
	const directory = "local:///mnt"
	const document = directory + "/note-00.md"
	body, failed := call("clara__library__list", map[string]any{"path": directory})
	if failed || !strings.Contains(body, "/mnt/note-00.md\tfile\t") {
		t.Fatalf("memory directory listing: %s", body)
	}
	stat, failed := call("clara__library__stat", map[string]any{"path": document})
	var info struct {
		Kind string
		Size int64
	}
	if err := json.Unmarshal([]byte(stat), &info); err != nil || failed || info.Kind != "file" {
		t.Fatalf("memory document stat: %s, %v", stat, err)
	}
	pattern, failed := call("clara__library__list", map[string]any{"path": directory, "pattern": "note-*.md", "limit": 1})
	if failed || info.Size <= 0 || !strings.Contains(pattern, fmt.Sprintf("/note-00.md\tfile\t%d", info.Size)) || !strings.Contains(pattern, "offset=1") {
		t.Fatalf("library path search: %s", pattern)
	}
	if body, failed := call("read", map[string]any{"path": document}); failed || !strings.Contains(body, "type: memory") {
		t.Fatalf("read memory front matter: %s", body)
	}
	edits := map[string]any{"path": document, "edits": []map[string]string{{"oldText": "type: memory", "newText": "type: memory\ndescription: team files"}}}
	if changed, failed := call("edit", edits); failed {
		t.Fatalf("update memory front matter: %s", changed)
	}
	if body, failed := call("read", map[string]any{"path": document}); failed || !strings.Contains(body, "description: team files") {
		t.Fatalf("changed memory metadata: %s", body)
	}
	if body, failed := call("clara__library__search", map[string]any{"path": directory, "query": "\u6ee1\u5802\u5f69"}); failed || !strings.Contains(body, "note-00.md:") {
		t.Fatalf("memory text search: %s", body)
	}
	if body, failed := call("clara__library__list", map[string]any{"query": "\u6ee1\u5802\u5f69", "path": directory}); failed || !strings.Contains(body, `"hits":[]`) {
		t.Fatalf("body-only search: %s", body)
	}
	search := map[string]any{"query": "\u5ba2\u6237\u7b14\u8bb0", "path": directory}
	seen := make(map[string]bool)
	pageSizes := []int{12, 12, 1}
	for pageNumber, size := range pageSizes {
		body, failed := call("clara__library__list", search)
		var page struct {
			Hits []struct {
				Path, Name, Kind string
				Size             int64
			}
			NextCursor string `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil || failed || len(page.Hits) != size {
			t.Fatalf("search page %d: %s, %v", pageNumber+1, body, err)
		}
		for _, hit := range page.Hits {
			name, rooted := strings.CutPrefix(hit.Path, directory+"/")
			if hit.Name != name || hit.Kind != "file" || hit.Size <= 0 || seen[hit.Path] || !rooted || strings.Contains(name, "/") || name == "foreign.md" {
				t.Fatalf("unexpected search hit %q", hit.Path)
			}
			seen[hit.Path] = true
		}
		if hasMore := pageNumber < len(pageSizes)-1; (page.NextCursor != "") != hasMore {
			t.Fatalf("unexpected cursor after search page %d: %q", pageNumber+1, page.NextCursor)
		}
		if pageNumber == 0 {
			_, rejected := call("clara__library__list", map[string]any{"query": "\u5173\u952e\u8bcd", "path": directory, "cursor": page.NextCursor})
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
