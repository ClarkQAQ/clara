package core

import (
	"encoding/json"
	"slices"
	"strings"

	"clara/pkg/model"
)

type scriptWait struct {
	ID      string                     `json:"id"`
	Run     json.RawMessage            `json:"run"`
	Sources map[string]string          `json:"sources"`
	Answers map[string]json.RawMessage `json:"answers,omitempty"`
}

type scriptState struct {
	Store map[string]json.RawMessage `json:"store"`
	Waits []scriptWait               `json:"waits,omitempty"`
}

// ScriptCheckpoint preserves the last committed store and outstanding questions
// when their original tool messages leave the active window.
func ScriptCheckpoint(history []Message) ([]byte, error) {
	state, err := scriptHistory(history)
	if err != nil || state.Store == nil && len(state.Waits) == 0 {
		return nil, err
	}
	return json.Marshal(state)
}

func scriptHistory(history []Message) (scriptState, error) {
	var state scriptState
	for _, m := range history {
		if m.Metadata != nil && len(m.Metadata.ScriptState) != 0 {
			state = scriptState{}
			if err := json.Unmarshal(m.Metadata.ScriptState, &state); err != nil {
				return state, err
			}
		}
		if m.Role == MessageRoleUser && len(state.Waits) > 0 && m.Metadata != nil && m.Metadata.QuestionID != "" {
			for _, p := range m.Content {
				if text, ok := model.AsMessagePart[TextPart](p); ok {
					matchScriptReplies(state.Waits, text.Text)
				}
			}
		}
		if m.Role != MessageRoleTool {
			continue
		}
		for _, p := range m.Content {
			part, ok := model.AsMessagePart[ToolResultPart](p)
			if !ok || !strings.Contains(part.ClientMetadata, `"script_id"`) {
				continue
			}
			meta := ScriptDetails(part.ClientMetadata)
			if meta.Store != nil {
				state.Store = meta.Store
			}
			if meta.Resumed {
				state.Waits = slices.DeleteFunc(state.Waits, func(w scriptWait) bool { return w.ID == meta.ID })
			}
			if len(meta.Waiting) == 0 {
				continue
			}
			wait := scriptWait{ID: meta.ID, Run: meta.Waiting, Sources: make(map[string]string)}
			for _, c := range meta.Calls {
				if c.Name != "clara__question__ask" && c.Name != "clara__question__ask_async" {
					continue
				}
				var receipt struct {
					ID string `json:"question_id"`
				}
				if json.Unmarshal([]byte(c.Text), &receipt) == nil && receipt.ID != "" {
					wait.Sources[receipt.ID] = c.ID
				}
			}
			state.Waits = append(state.Waits, wait)
		}
	}
	return state, nil
}

func matchScriptReplies(waits []scriptWait, text string) {
	_, body, ok := strings.Cut(text, "<send_user_message_question_reply>")
	data, _, closed := strings.Cut(body, "</send_user_message_question_reply>")
	var replies []json.RawMessage
	if !ok || !closed || json.Unmarshal([]byte(data), &replies) != nil {
		return
	}
	bySource := make(map[string][]json.RawMessage)
	for _, raw := range replies {
		var item struct {
			ID string `json:"questionItemId"`
		}
		var key []json.RawMessage
		var source string
		if json.Unmarshal(raw, &item) != nil || json.Unmarshal([]byte(item.ID), &key) != nil ||
			len(key) != 3 || json.Unmarshal(key[1], &source) != nil || source == "" {
			continue
		}
		bySource[source] = append(bySource[source], raw)
	}
	for i, w := range waits {
		if w.Answers != nil {
			continue
		}
		for source := range w.Sources {
			if len(bySource[source]) == 0 {
				continue
			}
			// The host resolves a batch once. Calls with only skipped items
			// receive an empty array when another call in this batch was answered.
			answers := make(map[string]json.RawMessage, len(w.Sources))
			for id, call := range w.Sources {
				answers[call] = scriptJSON(append([]json.RawMessage{}, bySource[id]...))
			}
			waits[i].Answers = answers
			break
		}
	}
}
