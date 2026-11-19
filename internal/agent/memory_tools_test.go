package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clara-cloud/internal/blob"
	"clara-code/pkg/model"
)

func TestAgentLongTermMemoryTools(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	index := s.Blobs.Scope(blob.Index)
	for i := range 51 {
		name := fmt.Sprintf("/客户资料/note-%02d.md", i)
		body := "---\nname: '[客户笔记]'\ndescription: '<entry>'\ntags: ['a*b']\n---\n关键词满堂彩"
		if i == 50 {
			body = "---\ntitle: 满堂彩\n---\n独立文档标题"
		}
		if err := index.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Write(ctx, "two", "/客户资料/foreign.md", []byte("关键词满堂彩"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	tools := s.memoryTools("one")
	for _, item := range tools {
		for _, parameter := range []string{"directory", "cursor"} {
			if _, ok := item.Info().Parameters[parameter]; !ok {
				t.Errorf("%s lacks parameter %q", item.Info().Name, parameter)
			}
		}
	}
	listed, err := tools[0].Run(ctx, model.ToolCall{Input: `{"directory":"/mnt/index/客户资料"}`})
	if err != nil {
		t.Fatal(err)
	}
	var listing struct {
		Markdown   string `json:"markdown"`
		NextCursor string `json:"nextCursor"`
	}
	if err := json.Unmarshal([]byte(listed.Content), &listing); err != nil {
		t.Fatal(err)
	}
	requirePromptText(t, listing.Markdown, `[\[客户笔记\]]`, `local:///mnt/index/%E5%AE%A2%E6%88%B7%E8%B5%84%E6%96%99/note-00.md`, `&lt;entry&gt;`, `a\*b`)
	if listing.NextCursor == "" || strings.Contains(listing.Markdown, "note-50.md") {
		t.Fatalf("invalid first Markdown listing page: %s", listed.Content)
	}
	listed, err = tools[0].Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"directory":"/mnt/index/客户资料","cursor":%q}`, listing.NextCursor)})
	if err != nil || !strings.Contains(listed.Content, "note-50.md") || strings.Contains(listed.Content, "note-00.md") {
		t.Fatalf("invalid second Markdown listing page: %s, %v", listed.Content, err)
	}
	search, err := tools[1].Run(ctx, model.ToolCall{Input: `{"query":"满堂彩","directory":"local:///mnt/index/客户资料"}`})
	if err != nil {
		t.Fatal(err)
	}
	var matching blob.IndexPage
	if err := json.Unmarshal([]byte(search.Content), &matching); err != nil || len(matching.Files) != 50 || matching.NextCursor == "" {
		t.Fatalf("first search page: %s, %v", search.Content, err)
	}
	if first, second := matching.Files[0], matching.Files[1]; first.Name != "满堂彩" || !strings.HasSuffix(first.Path, "note-50.md") || !strings.HasSuffix(second.Path, "note-00.md") {
		t.Fatalf("expected the title match before body matches: %s then %s", first.Path, second.Path)
	}
	search, err = tools[1].Run(ctx, model.ToolCall{Input: fmt.Sprintf(`{"query":"满堂彩","directory":"local:///mnt/index/客户资料","cursor":%q}`, matching.NextCursor)})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(search.Content), &matching); err != nil || len(matching.Files) != 1 || !strings.HasSuffix(matching.Files[0].Path, "note-49.md") {
		t.Fatalf("second search page crossed the account boundary or missed rows: %s, %v", search.Content, err)
	}
}
