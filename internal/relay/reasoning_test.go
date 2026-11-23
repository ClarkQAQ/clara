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
	const first = "{\"item_id\":\"one\",\"summary_index\":0,\"sequence_number\":1,\"delta\":\"\u7b2c\u4e00\u6bb5\"}"
	observe("response.reasoning_summary_text.delta", first)
	want("\u7b2c\u4e00\u6bb5", true)
	observe("response.reasoning_summary_text.delta", first)
	none()
	observe("response.output_item.added", `{"item":{"id":"two","type":"reasoning"}}`)
	observe("response.output_item.done", "{\"item\":{\"id\":\"one\",\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"\u7b2c\u4e00\u6bb5\"}]}}")
	none()
	observe("response.reasoning_summary_text.delta", "{\"item_id\":\"two\",\"summary_index\":0,\"delta\":\"\u7b2c\u4e8c\u6bb5\"}")
	want("\u7b2c\u4e00\u6bb5\n\n\u7b2c\u4e8c\u6bb5", true)
	observe("response.output_text.delta", "{\"delta\":\"\u5f00\u59cb\u56de\u7b54\"}")
	want("\u7b2c\u4e00\u6bb5\n\n\u7b2c\u4e8c\u6bb5", false)
	observe("response.reasoning_summary_text.delta", "{\"item_id\":\"two\",\"summary_index\":0,\"delta\":\"\u8865\u5145\"}")
	want("\u7b2c\u4e00\u6bb5\n\n\u7b2c\u4e8c\u6bb5\u8865\u5145", false)
	observe("response.completed", "{\"response\":{\"output\":[{\"id\":\"two\",\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f\"}]}]}}")
	none()
	if got := capture.Text(); got != "\u7b2c\u4e00\u6bb5\n\n\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f" {
		t.Fatalf("summary: %q", got)
	}
}

func TestReasoningSummaryFromTerminalFrameHasNoPreview(t *testing.T) {
	_, capture := CaptureReasoning(t.Context())
	summary := responseReasoning{capture: capture, items: make(map[string]*reasoningParts)}
	summary.observe("response.completed", map[string]json.RawMessage{
		"response": json.RawMessage("{\"output\":[{\"id\":\"reason\",\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"\u5df2\u5b8c\u6210\"}]}]}"),
	})
	select {
	case preview := <-capture.Updates():
		t.Fatalf("unexpected preview: %+v", preview)
	default:
	}
	if capture.Text() != "\u5df2\u5b8c\u6210" {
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
			observe("response.reasoning_summary_text.delta", "{\"item_id\":\"two\",\"delta\":\"\u7b2c\u4e8c\u9879\u6458\u8981\"}")
			summary := func() {
				observe("response.reasoning_summary_text.delta", "{\"item_id\":\"one\",\"delta\":\"\u7b2c\u4e00\u9879\u6458\u8981\"}")
			}
			content := func() {
				const delta = "{\"item_id\":\"one\",\"content_index\":1,\"sequence_number\":5,\"delta\":\"\u6b63\u6587\u7b2c\u4e8c\u6bb5\"}"
				observe("response.reasoning_text.delta", delta)
				observe("response.reasoning_text.delta", delta)
				observe("response.reasoning_text.delta", "{\"item_id\":\"one\",\"content_index\":1,\"sequence_number\":4,\"delta\":\"\u8fc7\u671f\"}")
				observe("response.reasoning_text.delta", "{\"item_id\":\"one\",\"content_index\":0,\"delta\":\"\u6b63\u6587\u7b2c\u4e00\u6bb5\"}")
			}
			if contentFirst {
				content()
				summary()
			} else {
				summary()
				content()
			}
			got := <-capture.Updates()
			want := "\u6b63\u6587\u7b2c\u4e00\u6bb5\n\n\u6b63\u6587\u7b2c\u4e8c\u6bb5\n\n\u7b2c\u4e8c\u9879\u6458\u8981"
			revision := uint64(0)
			if !contentFirst {
				revision = 1
			}
			if got != (ReasoningPreview{Text: want, Active: true, Revision: revision}) {
				t.Fatalf("preview: %+v", got)
			}
			observe("response.reasoning_text.done", "{\"item_id\":\"one\",\"content_index\":1,\"text\":\"\u6b63\u6587\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f\"}")
			observe("response.reasoning_text.delta", "{\"item_id\":\"one\",\"content_index\":1,\"sequence_number\":6,\"delta\":\"\u8fdf\u5230\"}")
			observe("response.output_item.done", "{\"item\":{\"id\":\"one\",\"type\":\"reasoning\",\"content\":[{\"type\":\"reasoning_text\",\"text\":\"\u6b63\u6587\u7b2c\u4e00\u6bb5\"},{\"type\":\"reasoning_text\",\"text\":\"\u6b63\u6587\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f\"}],\"summary\":[{\"type\":\"summary_text\",\"text\":\"\u4e0d\u5e94\u663e\u793a\"}]}}")
			if got := <-capture.Updates(); got.Text != "\u6b63\u6587\u7b2c\u4e00\u6bb5\n\n\u6b63\u6587\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f\n\n\u7b2c\u4e8c\u9879\u6458\u8981" || !got.Active {
				t.Fatalf("done: %+v", got)
			}
			observe("response.output_text.delta", "{\"delta\":\"\u56de\u7b54\"}")
			if got := <-capture.Updates(); got.Active {
				t.Fatalf("still thinking: %+v", got)
			}
			observe("response.completed", `{"response":{"output":[]}}`)
			if capture.Text() != "\u6b63\u6587\u7b2c\u4e00\u6bb5\n\n\u6b63\u6587\u7b2c\u4e8c\u6bb5\u7ec8\u7a3f\n\n\u7b2c\u4e8c\u9879\u6458\u8981" {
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
			reasoning.observe(kind, map[string]json.RawMessage{"response": json.RawMessage("{\"output\":[{\"id\":\"one\",\"type\":\"reasoning\",\"content\":[{\"type\":\"reasoning_text\",\"text\":\"\u601d\u8003\u6b63\u6587\"}],\"summary\":[{\"type\":\"summary_text\",\"text\":\"\u6458\u8981\"}]}]}")})
			if capture.Text() != "\u601d\u8003\u6b63\u6587" {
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
	reasoning.store("one", 0, "\u6458\u8981", false, false, nil)
	reasoning.store("one", 0, " \n", true, true, nil)
	if reasoning.text() != "\u6458\u8981" || reasoning.revision != 0 {
		t.Fatal("blank content hid summary")
	}
	reasoning.store("one", 0, "\u6b63\u6587", true, true, nil)
	if reasoning.text() != "\u6b63\u6587" || reasoning.revision != 1 {
		t.Fatal("content did not replace summary")
	}
	reasoning.store("one", 0, strings.Repeat("\u6587", maxReasoningBytes), true, false, nil)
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
