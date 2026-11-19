package knowledge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestWikiMarkdownRichRoundTrip(t *testing.T) {
	const source = "# 使用手册\n\n- [x] 中文事项\n- [ ] English **task**\n\n| 服务 | 结果 |\n| :--- | ---: |\n| **API** | Healthy \\| OK |\n\n[页面](/spaces/group/pages/doc) ![附件](/api/knowledge/spaces/group/pages/doc/attachments/image)\n\n```go\nfunc main() {}\n```\n"
	document, err := ParseEditorMarkdown(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"checked":true`, `"checked":false`, `"type":"table"`, `"align":"right"`, `"text":"Healthy | OK"`, `"type":"image"`, `"params":"go"`} {
		if !strings.Contains(string(document), fragment) {
			t.Fatalf("editor document omitted %s: %s", fragment, document)
		}
	}
	steps, err := ReplaceEditorMarkdown(document, strings.Replace(source, "English", "公开", 1))
	if err != nil {
		t.Fatal(err)
	}
	next, rendered, err := ApplyEditorSteps(document, steps)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseEditorMarkdown(rendered)
	if err != nil || string(parsed) != string(next) {
		t.Fatalf("round trip changed structure: %v\n%s\n%s\n%s", err, rendered, next, parsed)
	}
}

func TestWikiEditorRejectsInvalidStepsAndKeepsEmojiOffsets(t *testing.T) {
	document, err := ParseEditorMarkdown("中🐈语")
	if err != nil {
		t.Fatal(err)
	}
	valid := json.RawMessage(`{"stepType":"replace","from":4,"to":4,"slice":{"content":[{"type":"text","text":"文"}]}}`)
	_, body, err := ApplyEditorSteps(document, []json.RawMessage{valid})
	if err != nil || body != "中🐈文语" {
		t.Fatalf("applying Unicode step: %q, %v", body, err)
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{"stepType":"replace","from":99999,"to":99999}`),
		json.RawMessage(`{"stepType":"addMark","from":1,"to":2,"mark":{"type":"link","attrs":{"href":"javascript:alert(1)"}}}`),
		json.RawMessage(`{"stepType":"replace","from":1,"to":1,"slice":{"content":[{"type":"image","attrs":{"src":"data:text/html,hello"}}]}}`),
	} {
		if _, _, err := ApplyEditorSteps(document, []json.RawMessage{invalid}); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("edited with invalid XML/position %s: %v", invalid, err)
		}
	}
}
