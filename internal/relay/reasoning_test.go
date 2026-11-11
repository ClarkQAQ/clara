package relay

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReasoningPreviewPhases(t *testing.T) {
	_, capture := CaptureReasoning(t.Context())
	summary := responseReasoning{capture: capture, items: make(map[string]*reasoningParts), thinking: make(map[string]bool)}
	observe := func(kind, body string) {
		t.Helper()
		var frame map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &frame); err != nil {
			t.Fatal(err)
		}
		summary.observe(kind, frame)
	}
	want := func(text string, active bool) {
		t.Helper()
		select {
		case got := <-capture.Updates():
			if got != (ReasoningPreview{Text: text, Active: active}) {
				t.Fatalf("preview: %+v", got)
			}
		default:
			t.Fatal("missing preview")
		}
	}
	none := func() {
		t.Helper()
		select {
		case got := <-capture.Updates():
			t.Fatalf("unexpected preview: %+v", got)
		default:
		}
	}
	observe("response.output_item.added", `{"item":{"id":"one","type":"reasoning"}}`)
	none()
	const first = `{"item_id":"one","summary_index":0,"sequence_number":1,"delta":"第一段"}`
	observe("response.reasoning_summary_text.delta", first)
	want("第一段", true)
	observe("response.reasoning_summary_text.delta", first)
	none()
	observe("response.output_item.added", `{"item":{"id":"two","type":"reasoning"}}`)
	observe("response.output_item.done", `{"item":{"id":"one","type":"reasoning","summary":[{"type":"summary_text","text":"第一段"}]}}`)
	none()
	observe("response.reasoning_summary_text.delta", `{"item_id":"two","summary_index":0,"delta":"第二段"}`)
	want("第一段\n\n第二段", true)
	observe("response.output_text.delta", `{"delta":"开始回答"}`)
	want("第一段\n\n第二段", false)
	observe("response.reasoning_summary_text.delta", `{"item_id":"two","summary_index":0,"delta":"补充"}`)
	want("第一段\n\n第二段补充", false)
	observe("response.completed", `{"response":{"output":[{"id":"two","type":"reasoning","summary":[{"type":"summary_text","text":"第二段终稿"}]}]}}`)
	none()
	if got := capture.Text(); got != "第一段\n\n第二段终稿" {
		t.Fatalf("summary: %q", got)
	}
}

func TestReasoningSummaryFromTerminalFrameHasNoPreview(t *testing.T) {
	_, capture := CaptureReasoning(t.Context())
	summary := responseReasoning{capture: capture, items: make(map[string]*reasoningParts)}
	summary.observe("response.completed", map[string]json.RawMessage{
		"response": json.RawMessage(`{"output":[{"id":"reason","type":"reasoning","summary":[{"type":"summary_text","text":"已完成"}]}]}`),
	})
	select {
	case preview := <-capture.Updates():
		t.Fatalf("unexpected preview: %+v", preview)
	default:
	}
	if capture.Text() != "已完成" {
		t.Fatalf("summary: %q", capture.Text())
	}
}

func TestReasoningContentPriority(t *testing.T) {
	for _, contentFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "summary-first", true: "content-first"}[contentFirst], func(t *testing.T) {
			_, capture := CaptureReasoning(t.Context())
			reasoning := responseReasoning{capture: capture, items: make(map[string]*reasoningParts), thinking: make(map[string]bool)}
			observe := func(kind, body string) {
				t.Helper()
				var frame map[string]json.RawMessage
				if err := json.Unmarshal([]byte(body), &frame); err != nil {
					t.Fatal(err)
				}
				reasoning.observe(kind, frame)
			}
			observe("response.output_item.added", `{"item":{"id":"one","type":"reasoning"}}`)
			observe("response.output_item.added", `{"item":{"id":"two","type":"reasoning"}}`)
			// A later item's content can arrive before the first item's content.
			observe("response.reasoning_summary_text.delta", `{"item_id":"two","delta":"第二项摘要"}`)
			summary := func() {
				observe("response.reasoning_summary_text.delta", `{"item_id":"one","delta":"第一项摘要"}`)
			}
			content := func() {
				const delta = `{"item_id":"one","content_index":1,"sequence_number":5,"delta":"正文第二段"}`
				observe("response.reasoning_text.delta", delta)
				observe("response.reasoning_text.delta", delta)
				observe("response.reasoning_text.delta", `{"item_id":"one","content_index":1,"sequence_number":4,"delta":"过期"}`)
				observe("response.reasoning_text.delta", `{"item_id":"one","content_index":0,"delta":"正文第一段"}`)
			}
			if contentFirst {
				content()
				summary()
			} else {
				summary()
				content()
			}
			got := <-capture.Updates()
			want := "正文第一段\n\n正文第二段\n\n第二项摘要"
			revision := uint64(0)
			if !contentFirst {
				revision = 1
			}
			if got != (ReasoningPreview{Text: want, Active: true, Revision: revision}) {
				t.Fatalf("preview: %+v", got)
			}
			observe("response.reasoning_text.done", `{"item_id":"one","content_index":1,"text":"正文第二段终稿"}`)
			observe("response.reasoning_text.delta", `{"item_id":"one","content_index":1,"sequence_number":6,"delta":"迟到"}`)
			observe("response.output_item.done", `{"item":{"id":"one","type":"reasoning","content":[{"type":"reasoning_text","text":"正文第一段"},{"type":"reasoning_text","text":"正文第二段终稿"}],"summary":[{"type":"summary_text","text":"不应显示"}]}}`)
			if got := <-capture.Updates(); got.Text != "正文第一段\n\n正文第二段终稿\n\n第二项摘要" || !got.Active {
				t.Fatalf("done: %+v", got)
			}
			observe("response.output_text.delta", `{"delta":"回答"}`)
			if got := <-capture.Updates(); got.Active {
				t.Fatalf("still thinking: %+v", got)
			}
			observe("response.completed", `{"response":{"output":[]}}`)
			if capture.Text() != "正文第一段\n\n正文第二段终稿\n\n第二项摘要" {
				t.Fatal(capture.Text())
			}
		})
	}
}

func TestReasoningTerminalContent(t *testing.T) {
	for _, kind := range []string{"response.completed", "response.incomplete"} {
		t.Run(kind, func(t *testing.T) {
			_, capture := CaptureReasoning(t.Context())
			reasoning := responseReasoning{capture: capture, items: make(map[string]*reasoningParts)}
			reasoning.observe(kind, map[string]json.RawMessage{"response": json.RawMessage(`{"output":[{"id":"one","type":"reasoning","content":[{"type":"reasoning_text","text":"思考正文"}],"summary":[{"type":"summary_text","text":"摘要"}]}]}`)})
			if capture.Text() != "思考正文" {
				t.Fatal(capture.Text())
			}
			select {
			case preview := <-capture.Updates():
				t.Fatalf("terminal frame produced preview: %+v", preview)
			default:
			}
		})
	}
}

func TestReasoningLimitsAndEmptyContent(t *testing.T) {
	reasoning := responseReasoning{items: make(map[string]*reasoningParts)}
	reasoning.store("one", 0, "摘要", false, false, nil)
	reasoning.store("one", 0, " \n", true, true, nil)
	if reasoning.text() != "摘要" || reasoning.revision != 0 {
		t.Fatal("blank content hid summary")
	}
	reasoning.store("one", 0, "正文", true, true, nil)
	if reasoning.text() != "正文" || reasoning.revision != 1 {
		t.Fatal("content did not replace summary")
	}
	reasoning.store("one", 0, strings.Repeat("文", maxReasoningBytes), true, false, nil)
	reasoning.store("two", 0, "more", false, false, nil)
	if got := reasoning.text(); len(got) > maxReasoningBytes || !utf8.ValidString(got) {
		t.Fatalf("invalid clipped content: %d bytes", len(got))
	}
	for _, index := range []int{-1, 32} {
		if reasoning.store("invalid", index, "text", true, true, nil) {
			t.Fatal("accepted invalid index")
		}
	}
	if reasoning.store("", 0, "text", true, true, nil) {
		t.Fatal("accepted missing ID")
	}
}
