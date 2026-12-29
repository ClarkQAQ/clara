package provider

import (
	"fmt"
	"strings"

	yuzu "clara/pkg/model"
	openai "clara/pkg/model/internal/wire"
)

func reasoningMetadata(item openai.ResponseOutputItemUnion) yuzu.ProviderMetadata {
	meta := yuzu.ProviderMetadata{ReasoningItemID: item.ID}
	if item.EncryptedContent != "" {
		meta.EncryptedReasoning = &item.EncryptedContent
	}
	for _, summary := range item.Summary {
		meta.ReasoningSummary = append(meta.ReasoningSummary, summary.Text)
	}
	var inline strings.Builder
	for _, part := range item.Content {
		inline.WriteString(part.Text)
	}
	meta.ReasoningText = inline.String()
	if len(meta.ReasoningSummary) == 0 && meta.ReasoningText != "" {
		meta.ReasoningSummary = []string{meta.ReasoningText}
	}
	return meta
}

type responsePart struct {
	id        string
	reasoning bool
	source    string
	metadata  yuzu.ProviderMetadata
	text      strings.Builder
	inline    strings.Builder
}

type responseParts struct {
	active map[int64]*responsePart
	byID   map[string]int64
	yield  func(yuzu.StreamPart) bool
}

// Deltas may omit output_index and terminal arrays can omit reasoning items.
// The item ID remains stable when the same part moves between positions.
func (p *responseParts) resolve(index int64, id string) int64 {
	if id == "" {
		return index
	}
	if pos, ok := p.byID[id]; ok {
		return pos
	}
	for p.active[index] != nil {
		index++
	}
	return index
}

func (p *responseParts) reasoningDelta(index int64, id, text, source string, done bool) bool {
	index = p.resolve(index, id)
	part := p.active[index]
	if part != nil {
		if part.source != "" && part.source != source {
			// Keep the first preview, but retain raw text for replay even
			// when the terminal response omits this reasoning item.
			if source == "response.reasoning_text" {
				if done {
					part.inline.Reset()
				}
				part.inline.WriteString(text)
			}
			return true
		}
		if done {
			suffix, ok := strings.CutPrefix(text, part.text.String())
			if !ok {
				return true
			}
			text = suffix
		}
	}
	if !p.delta(index, id, text, true) {
		return false
	}
	p.active[index].source = source
	return true
}

func (p *responseParts) start(index int64, item openai.ResponseOutputItemUnion) bool {
	if index < 0 || p.active[index] != nil {
		p.yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeError, Error: yuzu.NewIncompleteStreamError()})
		return false
	}
	part := &responsePart{id: item.ID, reasoning: item.Type == "reasoning"}
	if part.id == "" {
		part.id = fmt.Sprint(index)
	}
	p.active[index] = part
	if item.ID != "" {
		p.byID[item.ID] = index
	}
	kind := yuzu.StreamPartTypeTextStart
	if part.reasoning {
		kind = yuzu.StreamPartTypeReasoningStart
		part.metadata = reasoningMetadata(item)
	} else {
		part.metadata.Phase = string(item.Phase)
	}
	return p.yield(yuzu.StreamPart{Type: kind, ID: part.id, ProviderMetadata: part.metadata})
}

func (p *responseParts) delta(index int64, id, value string, reasoning bool) bool {
	index = p.resolve(index, id)
	if p.active[index] == nil {
		item := openai.ResponseOutputItemUnion{ID: id, Type: "message"}
		if reasoning {
			item.Type = "reasoning"
		}
		if !p.start(index, item) {
			return false
		}
	}
	part := p.active[index]
	if part.reasoning != reasoning || id != "" && part.id != id {
		p.yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeError, Error: yuzu.NewIncompleteStreamError()})
		return false
	}
	kind := yuzu.StreamPartTypeTextDelta
	if reasoning {
		kind = yuzu.StreamPartTypeReasoningDelta
	}
	part.text.WriteString(value)
	return value == "" || p.yield(yuzu.StreamPart{Type: kind, ID: part.id, Delta: value, ProviderMetadata: part.metadata})
}

// The terminal output can supply data omitted from both deltas and item.done.
func (p *responseParts) finish(index int64, item openai.ResponseOutputItemUnion) bool {
	index = p.resolve(index, item.ID)
	if p.active[index] == nil && !p.start(index, item) {
		return false
	}
	part := p.active[index]
	var final strings.Builder
	kind := yuzu.StreamPartTypeTextEnd
	if part.reasoning {
		kind = yuzu.StreamPartTypeReasoningEnd
		meta := reasoningMetadata(item)
		if meta.EncryptedReasoning != nil {
			part.metadata.EncryptedReasoning = meta.EncryptedReasoning
		}
		if meta.ReasoningText != "" {
			part.metadata.ReasoningText = meta.ReasoningText
		} else if part.inline.Len() > 0 {
			part.metadata.ReasoningText = part.inline.String()
		}
		if len(meta.ReasoningSummary) > 0 {
			part.metadata.ReasoningSummary = meta.ReasoningSummary
			switch {
			case part.source == "response.reasoning_text":
				final.WriteString(meta.ReasoningText)
			case part.source == "response.reasoning_summary_text" && len(item.Summary) == 0:
				part.metadata.ReasoningSummary = []string{part.text.String()}
			default:
				final.WriteString(strings.Join(meta.ReasoningSummary, "\n"))
			}
		} else if part.text.Len() > 0 {
			part.metadata.ReasoningSummary = []string{part.text.String()}
		}
	} else {
		if item.Phase != "" {
			part.metadata.Phase = string(item.Phase)
		}
		for _, content := range item.Content {
			switch content.Type {
			case "output_text":
				final.WriteString(content.Text)
			case "refusal":
				final.WriteString(content.Refusal)
			}
		}
	}
	if final.Len() > 0 {
		suffix, ok := strings.CutPrefix(final.String(), part.text.String())
		if !ok {
			p.yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeError, Error: fmt.Errorf("responses: output[%d] changed after streaming", index)})
			return false
		}
		if suffix != "" && !p.delta(index, item.ID, suffix, part.reasoning) {
			return false
		}
	}
	delete(p.byID, part.id)
	delete(p.active, index)
	return p.yield(yuzu.StreamPart{Type: kind, ID: part.id, ProviderMetadata: part.metadata})
}
