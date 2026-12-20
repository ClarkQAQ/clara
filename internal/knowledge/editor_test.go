package knowledge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestWikiMarkdownRichRoundTrip(t *testing.T) {
	const source = "# \u4f7f\u7528\u624b\u518c\n\n- [x] \u4e2d\u6587\u4e8b\u9879\n- [ ] English **task**\n\n| \u670d\u52a1 | \u7ed3\u679c |\n| :--- | ---: |\n| **API** | Healthy \\| OK |\n\n[\u9875\u9762](/spaces/group/pages/doc) ![\u9644\u4ef6](/api/knowledge/spaces/group/pages/doc/attachments/image)\n\n```go\nfunc main() {}\n```\n"
	document, err := ParseEditorMarkdown(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"checked":true`, `"checked":false`, `"type":"table"`, `"align":"right"`, `"text":"Healthy | OK"`, `"type":"image"`, `"params":"go"`} {
		if !strings.Contains(string(document), fragment) {
			t.Fatalf("editor document omitted %s: %s", fragment, document)
		}
	}
	steps, err := ReplaceEditorMarkdown(t.Context(), document, strings.Replace(source, "English", "\u516c\u5f00", 1))
	if err != nil {
		t.Fatal(err)
	}
	next, rendered, err := ApplyEditorSteps(t.Context(), document, steps)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseEditorMarkdown(t.Context(), rendered)
	if err != nil || string(parsed) != string(next) {
		t.Fatalf("round trip changed structure: %v\n%s\n%s\n%s", err, rendered, next, parsed)
	}
}

func TestWikiEditorEquationsDiagramsAndFootnotes(t *testing.T) {
	const source = "Inline $\\alpha + 1$.[^a]\n\n$$\nx = y^2\n$$\n\n```mermaid\nflowchart LR\n  A --> B\n```\n\n[^a]: See **note**.\n"
	before, err := ParseEditorMarkdown(t.Context(), "Existing page")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := ReplaceEditorMarkdown(t.Context(), before, source)
	if err != nil {
		t.Fatal(err)
	}
	doc, markdown, err := ApplyEditorSteps(t.Context(), before, steps)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"math_inline", "math_block", "mermaid", "footnote_ref", "footnote"} {
		if !strings.Contains(string(doc), "\""+fragment+"\"") {
			t.Fatalf("missing %s in %s", fragment, doc)
		}
	}
	reparsed, err := ParseEditorMarkdown(t.Context(), markdown)
	if err != nil || string(reparsed) != string(doc) {
		t.Fatalf("round trip changed document: %v\n%s\n%s\n%s", err, markdown, doc, reparsed)
	}
}

func TestWikiEditorRejectsInvalidStepsAndKeepsEmojiOffsets(t *testing.T) {
	document, err := ParseEditorMarkdown(t.Context(), "\u4e2d\U0001f408\u8bed")
	if err != nil {
		t.Fatal(err)
	}
	valid := json.RawMessage("{\"stepType\":\"replace\",\"from\":4,\"to\":4,\"slice\":{\"content\":[{\"type\":\"text\",\"text\":\"\u6587\"}]}}")
	_, body, err := ApplyEditorSteps(t.Context(), document, []json.RawMessage{valid})
	if err != nil || body != "\u4e2d\U0001f408\u6587\u8bed" {
		t.Fatalf("applying Unicode step: %q, %v", body, err)
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{"stepType":"replace","from":99999,"to":99999}`),
		json.RawMessage(`{"stepType":"addMark","from":1,"to":2,"mark":{"type":"link","attrs":{"href":"javascript:alert(1)"}}}`),
		json.RawMessage(`{"stepType":"replace","from":1,"to":1,"slice":{"content":[{"type":"image","attrs":{"src":"data:text/html,hello"}}]}}`),
	} {
		if _, _, err := ApplyEditorSteps(t.Context(), document, []json.RawMessage{invalid}); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("edited with invalid XML/position %s: %v", invalid, err)
		}
	}
}
