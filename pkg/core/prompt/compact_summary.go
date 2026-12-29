package prompt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Send only the durable exchange. Describe attachments before applying model
// filters so foreground and background summaries receive the same references.
func (c Compactor) summaryMessages(history []model.Message) []model.Message {
	messages := DescribeMedia(history)
	for i, message := range messages {
		if message.Role == model.MessageRoleAssistant {
			messages[i].Content = slices.DeleteFunc(message.Content, func(part model.MessagePart) bool {
				_, reasoning := model.AsMessagePart[model.ReasoningPart](part)
				return reasoning
			})
		}
	}
	messages = slices.DeleteFunc(messages, func(m model.Message) bool { return len(m.Content) == 0 })
	if c.Project != nil {
		messages = c.Project(messages)
	}
	return messages
}

func (c Compactor) summarize(ctx context.Context, m model.LanguageModel, system string, history []model.Message) (string, error) {
	history = c.summaryMessages(history)
	instructions := c.Instructions
	if instructions == "" {
		instructions = Default("compact")
	}
	if !slices.ContainsFunc(history, summaryHistoryItem) {
		return "", errors.New("there is no conversation to summarize")
	}
	for i, message := range history {
		if text, ok := handoffProse(message); ok {
			history[i].Content = []model.MessagePart{text}
		}
	}
	originalMessages := len(history)
	var omittedResults int
	reduced := false
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		request := make([]model.Message, 0, len(history)+2)
		if system != "" {
			request = append(request, model.NewDeveloperMessage(system))
		}
		for _, message := range history {
			message.Metadata = nil
			request = append(request, message)
		}
		request = append(request, model.NewUserMessage(instructions))
		var overflow error
		attempt := 0
		waiting := false
		options := core.DefaultRetryOptions()
		if c.MaxRetries != nil {
			options.MaxRetries = *c.MaxRetries
		}
		if c.OnRetry != nil {
			options.OnRetry = func(err *core.ProviderError, delay time.Duration) {
				attempt++
				waiting = true
				c.OnRetry(ctx, attempt, err, delay)
			}
		}
		retry := core.RetryWithExponentialBackoffRespectingRetryHeaders[*model.Response](options)
		response, err := retry(ctx, func() (*model.Response, error) {
			if waiting {
				waiting = false
				c.OnRetry(ctx, 0, nil, 0)
			}
			response, err := m.Generate(ctx, model.Call{Prompt: request})
			if model.IsContextOverflowError(err) {
				// Shrink the request before retrying, even when the provider also
				// marks the error transient.
				overflow = err
				return nil, nil
			}
			return response, err
		})
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if overflow != nil {
			if c.exactSummary {
				return "", overflow
			}
			if !reduced {
				reduced = true
				history, omittedResults = lightweightSummary(history)
				if omittedResults > 0 {
					continue
				}
			}
			history = dropOldestSummaryItem(history)
			if !slices.ContainsFunc(history, summaryHistoryItem) {
				return "", overflow
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if response == nil {
			return "", errors.New("compaction returned no response")
		}
		if response.FinishReason == model.FinishReasonLength {
			return "", errors.New("compaction reached the model output token limit before completing the summary")
		}
		if response.FinishReason != model.FinishReasonStop {
			return "", fmt.Errorf("compaction did not return a complete summary (finish reason %q)", response.FinishReason)
		}
		var text []string
		for _, part := range response.Content {
			if _, ok := model.AsContentType[model.ToolCallContent](part); ok {
				return "", errors.New("compaction returned an unexpected tool call")
			}
			if item, ok := model.AsContentType[model.TextContent](part); ok && strings.TrimSpace(item.Text) != "" {
				text = append(text, item.Text)
			}
		}
		if len(text) == 0 {
			return "", errors.New("compaction returned an empty summary")
		}
		summary := strings.Join(text, "\n")
		if originalMessages > len(history) || omittedResults > 0 {
			summary += fmt.Sprintf("\n\n[Context overflow during compaction. Removed %d messages and abbreviated %d tool results in the summary request.]", originalMessages-len(history), omittedResults)
		}
		return summary, nil
	}
}

func summaryHistoryItem(message model.Message) bool {
	return len(message.Content) > 0 && message.Role != model.MessageRoleSystem && message.Role != model.MessageRoleDeveloper &&
		(message.Metadata == nil || message.Metadata.Kind != "context")
}

// Preserve the complete exchange on the first overflow. Only replace tool
// payloads when the omission notice is smaller than the original output.
func lightweightSummary(history []model.Message) ([]model.Message, int) {
	out := slices.Clone(history)
	omitted := 0
	for i, message := range history {
		out[i].Content = slices.Clone(message.Content)
		for j, part := range message.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			var text, kind string
			if value, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
				text, kind = value.Text, "Tool output"
			} else if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Output); ok && failure.Error != nil {
				text, kind = failure.Error.Error(), "Tool error"
			} else {
				continue
			}
			notice := fmt.Sprintf("[%s omitted for compaction after context overflow (%d text bytes)]", kind, len(text))
			if len(text) <= len(notice) {
				continue
			}
			if result.Output.GetType() == model.ToolResultContentTypeError {
				result.Output = model.ToolResultOutputContentError{Error: errors.New(notice)}
			} else {
				result.Output = model.ToolResultOutputContentText{Text: notice}
			}
			out[i].Content[j] = result
			omitted++
		}
	}
	return out, omitted
}

// A request that drops a call must also drop its outputs, even when parallel
// results arrive in separate messages or share a message with other output.
func dropOldestSummaryItem(history []model.Message) []model.Message {
	active := activeSubmission(history)
	at := 0
	for ; at < len(history); at++ {
		message := history[at]
		if handoffMessage(message) || at >= active && message.Role == model.MessageRoleUser && summaryHistoryItem(message) {
			continue
		}
		break
	}
	if at == len(history) {
		return nil
	}
	calls := make(map[string]bool)
	for _, part := range history[at].Content {
		if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
			calls[call.ToolCallID] = true
		}
	}
	if len(calls) == 0 && at == 0 {
		return history[1:]
	}
	out := slices.Clone(history[:at])
	for _, message := range history[at+1:] {
		if message.Role == model.MessageRoleTool && len(calls) > 0 {
			message.Content = slices.DeleteFunc(slices.Clone(message.Content), func(part model.MessagePart) bool {
				result, ok := model.AsMessagePart[model.ToolResultPart](part)
				if !ok || result.ProviderExecuted || !calls[result.ToolCallID] {
					return false
				}
				delete(calls, result.ToolCallID)
				return true
			})
			if len(message.Content) == 0 {
				continue
			}
		}
		out = append(out, message)
	}
	return out
}

// A cut before an assistant or steering message can leave part of one long
// task in the prefix. Give that task its own checkpoint before resuming it.
func splitTurn(history []model.Message, cut int) bool {
	return cut > 0 && cut < len(history) && activeSubmission(history[:cut+1]) < cut
}

// A split immediately after the previous handoff has no new history to
// summarize. Reuse its text and rebuild the file list from saved operations.
func previousHandoff(history []model.Message) string {
	var previous string
	for _, m := range history {
		if !summaryHistoryItem(m) {
			continue
		}
		if previous != "" {
			return ""
		}
		text, ok := handoffProse(m)
		if !ok {
			return ""
		}
		previous = strings.TrimPrefix(text.Text, "Prior conversation handoff:\n")
	}
	return previous
}

func (c Compactor) summarizePrefix(ctx context.Context, m model.LanguageModel, system string, history []model.Message, split bool) (string, error) {
	if !split {
		return c.summarize(ctx, m, system, history)
	}
	start := activeSubmission(history)
	var previous string
	if start > 0 && completeTools(history[:start]) && slices.ContainsFunc(history[:start], summaryHistoryItem) {
		previous = previousHandoff(history[:start])
		if previous == "" {
			var err error
			previous, err = c.summarize(ctx, m, system, history[:start])
			if err != nil {
				return "", err
			}
		}
		previous += "\n\n---\n\n"
		history = history[start:]
	}
	if c.Instructions == "" {
		c.Instructions = Default("compact")
	}
	c.Instructions += "\nThis is the prefix of an ongoing task. Record the original request, progress so far, and context needed to continue. Later messages are retained separately. Do not infer their content."
	progress, err := c.summarize(ctx, m, system, history)
	if err != nil {
		return "", err
	}
	return previous + progress, nil
}
