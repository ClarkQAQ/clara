package relay

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
)

type reasoningKey struct{}

// ReasoningCapture is scoped to one model step, including converted responses.
type ReasoningCapture struct {
	mu      sync.Mutex
	text    string
	updates chan ReasoningPreview
}

type ReasoningPreview struct {
	Text     string `json:"text"`
	Active   bool   `json:"active"`
	Revision uint64 `json:"revision,omitempty"`
}

func CaptureReasoning(ctx context.Context) (context.Context, *ReasoningCapture) {
	capture := &ReasoningCapture{updates: make(chan ReasoningPreview, 1)}
	return context.WithValue(ctx, reasoningKey{}, capture), capture
}

func (c *ReasoningCapture) Updates() <-chan ReasoningPreview { return c.updates }

func (c *ReasoningCapture) preview(value ReasoningPreview) {
	// The reader only needs the newest snapshot, even when the stream is fast.
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.updates:
	default:
	}
	c.updates <- value
}

func (c *ReasoningCapture) Text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text
}

const maxReasoningBytes = 16 << 10

type responseReasoning struct {
	capture   *ReasoningCapture
	items     map[string]*reasoningParts
	order     []string
	thinking  map[string]bool
	answering bool
	last      ReasoningPreview
	revision  uint64
}

type reasoningParts struct {
	summary map[int]*reasoningPart
	content map[int]*reasoningPart
}

func (p *reasoningParts) hasContent() bool {
	for _, part := range p.content {
		if strings.TrimSpace(strings.ToValidUTF8(string(part.text), "")) != "" {
			return true
		}
	}
	return false
}

type reasoningPart struct {
	text     []byte
	sequence *int64
	done     bool
}

type reasoningItem struct {
	ID      string
	Type    string
	Summary []reasoningText
	Content []reasoningText
}

type reasoningText struct {
	Type string
	Text string
}

func (s *responseReasoning) parts(id string) *reasoningParts {
	if id == "" || len(id) > 512 {
		return nil
	}
	if parts := s.items[id]; parts != nil {
		return parts
	}
	if len(s.order) >= 32 {
		return nil
	}
	parts := &reasoningParts{summary: make(map[int]*reasoningPart), content: make(map[int]*reasoningPart)}
	s.items[id] = parts
	s.order = append(s.order, id)
	return parts
}

func (s *responseReasoning) store(id string, index int, text string, content, appendText bool, sequence *int64) bool {
	if id == "" || len(id) > 512 || index < 0 || index >= 32 || text == "" {
		return false
	}
	group := s.parts(id)
	if group == nil {
		return false
	}
	hadContent := group.hasContent()
	parts := group.summary
	if content {
		parts = group.content
	}
	part := parts[index]
	if part == nil {
		part = &reasoningPart{}
		parts[index] = part
	}
	if appendText {
		if part.done || (sequence != nil && part.sequence != nil && *sequence <= *part.sequence) {
			return false
		}
		part.sequence = sequence
		if len(part.text) == maxReasoningBytes {
			return false
		}
	} else {
		text = text[:min(len(text), maxReasoningBytes)]
		unchanged := string(part.text) == text
		part.text = part.text[:0]
		part.done = true
		part.text = append(part.text, text...)
		if unchanged {
			return false
		}
	}
	if appendText {
		part.text = append(part.text, text[:min(len(text), maxReasoningBytes-len(part.text))]...)
	}
	if content && !hadContent && group.hasContent() && len(group.summary) > 0 {
		s.revision++
	}
	return true
}

func (s *responseReasoning) item(item reasoningItem) {
	if item.Type != "reasoning" {
		return
	}
	for index, part := range item.Summary {
		if part.Type == "summary_text" {
			s.store(item.ID, index, part.Text, false, false, nil)
		}
	}
	for index, part := range item.Content {
		if part.Type == "reasoning_text" {
			s.store(item.ID, index, part.Text, true, false, nil)
		}
	}
}

func (s *responseReasoning) observe(kind string, frame map[string]json.RawMessage) {
	switch kind {
	case "response.output_item.added":
		var item reasoningItem
		if json.Unmarshal(frame["item"], &item) == nil {
			if item.Type == "reasoning" {
				s.track(item.ID)
			} else if strings.HasSuffix(item.Type, "_call") {
				s.beginAnswer()
			}
		}
	case "response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta":
		var delta string
		if json.Unmarshal(frame["delta"], &delta) == nil && delta != "" {
			s.beginAnswer()
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_summary_part.done",
		"response.reasoning_text.delta", "response.reasoning_text.done":
		var id, text string
		var index int
		_ = json.Unmarshal(frame["item_id"], &id)
		content := kind == "response.reasoning_text.delta" || kind == "response.reasoning_text.done"
		indexField := "summary_index"
		if content {
			indexField = "content_index"
		}
		_ = json.Unmarshal(frame[indexField], &index)
		switch kind {
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			var sequence *int64
			_ = json.Unmarshal(frame["sequence_number"], &sequence)
			_ = json.Unmarshal(frame["delta"], &text)
			if s.store(id, index, text, content, true, sequence) {
				s.track(id)
				s.publishPreview()
			}
		case "response.reasoning_summary_text.done", "response.reasoning_text.done":
			_ = json.Unmarshal(frame["text"], &text)
			if s.store(id, index, text, content, false, nil) && s.last.Text != "" {
				s.publishPreview()
			}
		default:
			var part struct{ Type, Text string }
			_ = json.Unmarshal(frame["part"], &part)
			if part.Type == "summary_text" && s.store(id, index, part.Text, false, false, nil) && s.last.Text != "" {
				s.publishPreview()
			}
		}
	case "response.output_item.done":
		var item reasoningItem
		if json.Unmarshal(frame["item"], &item) == nil {
			if item.Type == "reasoning" {
				s.item(item)
				if item.ID != "" && len(item.ID) <= 512 && (len(s.thinking) < 32 || s.thinking[item.ID]) {
					s.thinking[item.ID] = false
				}
				s.publishPreview()
			} else if item.Type == "message" || strings.HasSuffix(item.Type, "_call") {
				s.beginAnswer()
			}
		}
	case "response.completed", "response.incomplete":
		var response struct{ Output []reasoningItem }
		if json.Unmarshal(frame["response"], &response) == nil {
			for _, item := range response.Output {
				s.item(item)
			}
		}
		s.capture.mu.Lock()
		s.capture.text = s.text()
		s.capture.mu.Unlock()
	}
}

func (s *responseReasoning) track(id string) {
	if s.parts(id) == nil {
		return
	}
	if _, known := s.thinking[id]; !known && id != "" && len(id) <= 512 && len(s.thinking) < 32 {
		s.thinking[id] = true
	}
}

func (s *responseReasoning) beginAnswer() {
	if !s.answering {
		s.answering = true
		s.publishPreview()
	}
}

func (s *responseReasoning) publishPreview() {
	var active bool
	if !s.answering {
		for _, pending := range s.thinking {
			active = active || pending
		}
	}
	preview := ReasoningPreview{Text: s.text(), Active: active, Revision: s.revision}
	if preview.Text != "" && preview != s.last {
		s.last = preview
		s.capture.preview(preview)
	}
}

func (s *responseReasoning) text() string {
	var text strings.Builder
	for _, id := range s.order {
		group := s.items[id]
		parts := group.summary
		if group.hasContent() {
			parts = group.content
		}
		indices := make([]int, 0, len(parts))
		for index := range parts {
			indices = append(indices, index)
		}
		slices.Sort(indices)
		for _, index := range indices {
			if part := strings.TrimSpace(strings.ToValidUTF8(string(parts[index].text), "")); part != "" && text.Len() < maxReasoningBytes {
				if text.Len() > 0 {
					if maxReasoningBytes-text.Len() <= 2 {
						return strings.TrimSpace(text.String())
					}
					text.WriteString("\n\n")
				}
				remaining := max(0, maxReasoningBytes-text.Len())
				text.WriteString(strings.ToValidUTF8(part[:min(len(part), remaining)], ""))
			}
		}
	}
	return strings.TrimSpace(text.String())
}
