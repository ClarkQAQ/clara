package core

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"clara/pkg/model"
)

const suggestionPrompt = `Clara generated this request for an optional draft in the user's message box.
Predict the next message this user is most likely to type, using the full conversation. Match their language, voice and level of detail. Consider whether they would revise, apply, reuse or extend something already produced. Preserve its purpose and any linked requirements. Otherwise choose a natural reply, question or continuation grounded in what they said. Do not invent facts, preferences or a new task.
Return only one concise line of plain text in the user's voice. Do not explain, offer alternatives, answer as the assistant or call tools. If no specific next message is supported, return null.`

// SuggestionSource owns the final prepared input and reply for one prediction.
// Hosts decide whether the turn is eligible after committing its result.
type SuggestionSource struct {
	used     atomic.Bool
	language LanguageModel
	call     Call
	route    string
}

func newSuggestionSource(language LanguageModel, call Call, reply []Message, route string) *SuggestionSource {
	prompt := make(Prompt, 0, len(call.Prompt)+len(reply)+1)
	prompt = append(prompt, call.Prompt...)
	prompt = append(prompt, reply...)
	for i := range prompt {
		prompt[i].Metadata = nil
		prompt[i].ProviderOptions.ExtraFields = cloneFields(prompt[i].ProviderOptions.ExtraFields)
		prompt[i].Content = slices.Clone(prompt[i].Content)
		for j, part := range prompt[i].Content {
			prompt[i].Content[j] = suggestionPart(part)
		}
	}
	call.Prompt = append(prompt, NewUserMessage(suggestionPrompt))
	call.Headers = maps.Clone(call.Headers)
	call.MaxOutputTokens = cloneParam(call.MaxOutputTokens)
	call.Temperature = cloneParam(call.Temperature)
	call.TopP = cloneParam(call.TopP)
	call.TopK = cloneParam(call.TopK)
	call.PresencePenalty = cloneParam(call.PresencePenalty)
	call.FrequencyPenalty = cloneParam(call.FrequencyPenalty)
	call.Tools = slices.Clone(call.Tools)
	for i, tool := range call.Tools {
		switch t := tool.(type) {
		case FunctionTool:
			t.InputSchema = cloneFields(t.InputSchema)
			t.ProviderOptions.ExtraFields = cloneFields(t.ProviderOptions.ExtraFields)
			call.Tools[i] = t
		case ProviderDefinedTool:
			t.Args = cloneFields(t.Args)
			call.Tools[i] = t
		}
	}
	call.ScriptTools = nil
	call.ToolChoice = new(model.ToolChoiceNone)
	call.ProviderOptions = suggestionOptions(call.ProviderOptions)
	return &SuggestionSource{language: language, call: call, route: route}
}

func cloneParam[T any](value *T) *T {
	if value == nil {
		return nil
	}
	return new(*value)
}

func suggestionOptions(o ProviderOptions) ProviderOptions {
	o.User = cloneParam(o.User)
	o.ReasoningEffort = cloneParam(o.ReasoningEffort)
	o.ParallelToolCalls = cloneParam(o.ParallelToolCalls)
	o.Store = cloneParam(o.Store)
	o.Metadata = cloneFields(o.Metadata)
	o.PromptCacheKey = cloneParam(o.PromptCacheKey)
	o.SafetyIdentifier = cloneParam(o.SafetyIdentifier)
	o.ServiceTier = cloneParam(o.ServiceTier)
	o.TextVerbosity = cloneParam(o.TextVerbosity)
	o.LogitBias = maps.Clone(o.LogitBias)
	o.LogProbs = cloneParam(o.LogProbs)
	o.TopLogProbs = cloneParam(o.TopLogProbs)
	o.MaxCompletionTokens = cloneParam(o.MaxCompletionTokens)
	o.Prediction = cloneFields(o.Prediction)
	o.StructuredOutputs = cloneParam(o.StructuredOutputs)
	o.Include = slices.Clone(o.Include)
	o.Instructions = cloneParam(o.Instructions)
	o.MaxToolCalls = cloneParam(o.MaxToolCalls)
	o.PreviousResponseID = cloneParam(o.PreviousResponseID)
	o.ReasoningSummary = cloneParam(o.ReasoningSummary)
	o.StrictJSONSchema = cloneParam(o.StrictJSONSchema)
	o.ExtraFields = cloneFields(o.ExtraFields)
	o.ExtraBody = cloneFields(o.ExtraBody)
	if o.ExtraBody["tool_choice"] != nil || o.ExtraBody["tools"] != nil {
		o.ExtraBody["tool_choice"] = "none"
	}
	return o
}

func suggestionPart(part MessagePart) MessagePart {
	switch p := part.(type) {
	case TextPart, *TextPart:
		text, _ := model.AsMessagePart[TextPart](p)
		text.ProviderOptions.ExtraFields = cloneFields(text.ProviderOptions.ExtraFields)
		return text
	case ToolCallPart, *ToolCallPart:
		call, _ := model.AsMessagePart[ToolCallPart](p)
		call.ProviderOptions.ExtraFields = cloneFields(call.ProviderOptions.ExtraFields)
		return call
	case FilePart, *FilePart:
		file, _ := model.AsMessagePart[FilePart](p)
		file.ProviderOptions.ExtraFields = cloneFields(file.ProviderOptions.ExtraFields)
		file.Data = slices.Clone(file.Data)
		return file
	case ReasoningPart, *ReasoningPart:
		reasoning, _ := model.AsMessagePart[ReasoningPart](p)
		reasoning.ProviderOptions.ExtraFields = cloneFields(reasoning.ProviderOptions.ExtraFields)
		reasoning.Encrypted = cloneParam(reasoning.Encrypted)
		return reasoning
	case ToolResultPart, *ToolResultPart:
		result, _ := model.AsMessagePart[ToolResultPart](p)
		result.ProviderOptions.ExtraFields = cloneFields(result.ProviderOptions.ExtraFields)
		if media, ok := model.AsToolResultOutputType[ToolResultOutputContentMedia](result.Output); ok {
			media.AdditionalImages = slices.Clone(media.AdditionalImages)
			media.ImageOffsets = slices.Clone(media.ImageOffsets)
			result.Output = media
		}
		return result
	default:
		return part
	}
}

// Predict makes a single model call without invoking the agent loop. The
// caller owns the reported usage, even when no draft is available.
func (s *SuggestionSource) Predict(ctx context.Context) (string, Usage, error) {
	if !s.used.CompareAndSwap(false, true) {
		return "", Usage{}, errors.New("suggestion source already consumed")
	}
	language, call := s.language, s.call
	s.language, s.call = nil, Call{}
	if err := ctx.Err(); err != nil {
		return "", Usage{}, err
	}
	ctx = model.WithSuggestionRequest(ctx, &model.SuggestionRequest{Predict: true, Route: s.route})
	response, err := language.Generate(ctx, call)
	if response == nil {
		if err == nil {
			err = errors.New("model returned no suggestion response")
		}
		return "", Usage{}, err
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil || response.FinishReason != FinishReasonStop {
		return "", response.Usage, err
	}
	var text strings.Builder
	for _, part := range response.Content {
		if item, ok := model.AsContentType[TextContent](part); ok {
			text.WriteString(item.Text)
		} else if _, ok := model.AsContentType[ReasoningContent](part); !ok {
			return "", response.Usage, nil
		}
	}
	draft := strings.TrimSpace(text.String())
	if strings.ContainsAny(draft, "\r\n") || strings.EqualFold(draft, "null") {
		return "", response.Usage, nil
	}
	return draft, response.Usage, nil
}
