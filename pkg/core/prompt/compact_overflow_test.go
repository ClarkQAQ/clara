package prompt_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func overflowTranscript() []model.Message {
	handoff := model.NewUserMessage("Previous findings")
	handoff.Metadata = &model.MessageMetadata{Kind: "handoff"}
	task := model.NewUserMessage("Original request", model.FilePart{Filename: "shot.png", MediaType: "image/png", Data: []byte("pixels")})
	steer := model.NewUserMessage("Include the tests")
	steer.Metadata = &model.MessageMetadata{Kind: "steering"}
	return []model.Message{
		handoff, task,
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "a", ToolName: "read", Input: `{"path":"x"}`},
			model.ToolCallPart{ToolCallID: "b", ToolName: "view", Input: `{"path":"y"}`},
			model.ToolCallPart{ToolCallID: "c", ToolName: "shell", Input: `{"command":"pwd"}`},
			model.ToolCallPart{ToolCallID: "d", ToolName: "list", Input: "{}"},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "b", Output: model.ToolResultOutputContentMedia{MediaType: "image/png", Text: "caption", Data: "YQ=="}},
			model.ToolResultPart{ToolCallID: "a", Output: model.ToolResultOutputContentText{Text: strings.Repeat("large", 1000)}},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "c", Output: model.ToolResultOutputContentError{Error: errors.New(strings.Repeat("error", 1000))}},
			model.ToolResultPart{ToolCallID: "d", Output: model.ToolResultOutputContentText{Text: "folder"}},
		}},
		steer,
	}
}

func TestSummaryOverflowLightensToolPayloadsBeforeDroppingMessages(t *testing.T) {
	history := overflowTranscript()
	var requests [][]model.Message
	m := recordingSummaryModel{generate: func(call model.Call) (*model.Response, error) {
		requests = append(requests, call.Prompt)
		if len(requests) == 1 {
			return nil, errors.New("context_length_exceeded")
		}
		return trialSummary("Recovered."), nil
	}}
	out, err := (prompt.Compactor{Force: true}).Fit(t.Context(), m, "", history, nil)
	if err != nil || len(requests) != 2 || !strings.Contains(windowText(out), "Recovered.") || !strings.Contains(windowText(out), "abbreviated 2 tool results") {
		t.Fatalf("expected one reduced retry, got %d attempts: %v", len(requests), err)
	}
	described := prompt.DescribeMedia(history)
	if !reflect.DeepEqual(history, overflowTranscript()) || !reflect.DeepEqual(requests[0][1].Content, described[1].Content) ||
		!reflect.DeepEqual(requests[0][3:5], described[3:5]) || !reflect.DeepEqual(out[0], history[1]) {
		t.Fatal("projection changed the original transcript, attachment or first request")
	}
	p := requests[1]
	if len(p) != len(history)+1 || !reflect.DeepEqual(p[2], history[2]) || !strings.Contains(windowText(p), "[Attachment: shot.png (image/png)]") {
		t.Fatal("retry lost the paired calls or attachment reference")
	}
	media := p[3].Content[0].(model.ToolResultPart)
	text := p[3].Content[1].(model.ToolResultPart)
	failure := p[4].Content[0].(model.ToolResultPart)
	if media.ToolCallID != "b" || media.Output.(model.ToolResultOutputContentText).Text != "[Media: image/png] caption" ||
		text.ToolCallID != "a" || !strings.Contains(text.Output.(model.ToolResultOutputContentText).Text, "omitted for compaction after context overflow (5000 text bytes)") ||
		failure.ToolCallID != "c" || !strings.Contains(failure.Output.(model.ToolResultOutputContentError).Error.Error(), "Tool error omitted") ||
		!reflect.DeepEqual(p[4].Content[1], history[4].Content[1]) {
		t.Fatal("retry lost call IDs, output notices, failure status or short results")
	}
}

func TestSummaryOverflowRetainsTaskAndHandoffOrRollsBack(t *testing.T) {
	history := overflowTranscript()
	overflow := &model.ProviderError{ContextTooLargeErr: true}
	attempts := 0
	m := recordingSummaryModel{generate: func(call model.Call) (*model.Response, error) {
		attempts++
		text := windowText(call.Prompt)
		for _, keep := range []string{"Previous findings", "Original request", "Include the tests"} {
			if !strings.Contains(text, keep) {
				t.Fatalf("lost %q on attempt %d", keep, attempts)
			}
		}
		if attempts == 3 && len(call.Prompt) != 4 {
			t.Fatal("incomplete tool group survived pruning")
		}
		return nil, overflow
	}}
	out, err := (prompt.Compactor{Force: true}).Fit(t.Context(), m, "", history, nil)
	if !errors.Is(err, overflow) || attempts != 3 || out != nil || !reflect.DeepEqual(history, overflowTranscript()) {
		t.Fatalf("unsafe retry or rollback after %d attempts: %v", attempts, err)
	}
}

func TestBackgroundSummaryOverflowDoesNotReduceInput(t *testing.T) {
	overflow := &model.ProviderError{ContextTooLargeErr: true}
	m := &trialModel{name: "exact", first: func(context.Context, model.Call) (*model.Response, error) {
		return nil, overflow
	}}
	candidate, err := summaryTrial().StartSummary(t.Context(), m, "", overflowTranscript())
	if err != nil {
		t.Fatal(err)
	}
	defer candidate.Cancel()
	if _, err := candidate.Result(); !errors.Is(err, overflow) || m.calls.Load() != 1 {
		t.Fatal("background summary retried with a reduced prefix", err)
	}
}
