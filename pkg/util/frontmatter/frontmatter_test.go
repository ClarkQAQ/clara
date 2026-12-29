package frontmatter

import (
	"reflect"
	"testing"
)

func TestParsePreservesHeaders(t *testing.T) {
	for _, header := range []string{"\uFEFF---\r\ntitle: note\r\n...\r\n", "+++\ntitle = 'note'\n+++\n"} {
		raw := header + "正文\n---\n"
		doc, fields := Parse(raw, len(header))
		if doc.Header != header || doc.Body != "正文\n---\n" || fields["title"] != "note" {
			t.Fatalf("document = %#v, fields = %+v", doc, fields)
		}
		fields["nested"] = map[string]any{"key": true}
		encoded, err := Encode(doc.Delimiter, fields)
		if err != nil {
			t.Fatal(err)
		}
		next, got := Parse(encoded+doc.Body, len(encoded))
		if next.Body != doc.Body || next.Delimiter != doc.Delimiter || !reflect.DeepEqual(got, fields) {
			t.Fatalf("round trip: %+v, %+v", next, got)
		}
		for _, limit := range []int{-1, 0, len(header) - 3} {
			if short := Split(raw, limit); short.Header != "" || short.Body != raw {
				t.Fatalf("limit %d: %+v", limit, short)
			}
		}
	}
}

func TestMalformedAndPlainText(t *testing.T) {
	for _, raw := range []string{"body", "---\nvalue: [\n---\nmarkdown", "+++\nx =\n+++\n"} {
		doc, fields := Parse(raw, len(raw))
		if doc.Body != raw || doc.Header != "" || doc.Delimiter != "---" || len(fields) > 0 {
			t.Fatalf("document = %#v, fields = %+v", doc, fields)
		}
	}
}
