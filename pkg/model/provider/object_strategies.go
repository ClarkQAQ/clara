package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	yuzu "clara/pkg/model"
	"clara/pkg/model/schema"
)

func objectModelCall(call yuzu.ObjectCall) yuzu.Call {
	return yuzu.Call{
		Prompt:           call.Prompt,
		MaxOutputTokens:  call.MaxOutputTokens,
		Temperature:      call.Temperature,
		TopP:             call.TopP,
		PresencePenalty:  call.PresencePenalty,
		FrequencyPenalty: call.FrequencyPenalty,
		ProviderOptions:  call.ProviderOptions,
	}
}

func strictObjectSchema(call yuzu.ObjectCall) (string, map[string]any) {
	fields := schema.ToMap(call.Schema)
	addAdditionalPropertiesFalse(fields)
	return cmp.Or(call.SchemaName, "response"), fields
}

func objectFallbackCall(call yuzu.ObjectCall) yuzu.Call {
	request := objectModelCall(call)
	request.TopK, request.UserAgent, request.Headers = call.TopK, call.UserAgent, call.Headers
	return request
}

func objectToolCall(call yuzu.ObjectCall) (yuzu.Call, string) {
	tool := yuzu.FunctionTool{
		Name:        cmp.Or(call.SchemaName, "generate_object"),
		Description: cmp.Or(call.SchemaDescription, "Generate a structured object matching the schema"),
		InputSchema: schema.ToMap(call.Schema),
	}
	request := objectFallbackCall(call)
	request.Tools = []yuzu.Tool{tool}
	request.ToolChoice = new(yuzu.SpecificToolChoice(tool.Name))
	return request, tool.Name
}

func objectTextCall(call yuzu.ObjectCall, definition any) (yuzu.Call, error) {
	jsonSchemaBytes, err := json.Marshal(definition)
	if err != nil {
		return yuzu.Call{}, fmt.Errorf("failed to marshal schema: %w", err)
	}

	schemaInstruction := fmt.Sprintf(
		"You must respond with valid JSON that matches this schema: %s\n"+
			"Respond ONLY with the JSON object, no additional text or explanation.",
		string(jsonSchemaBytes),
	)

	enhancedPrompt := make(yuzu.Prompt, 0, len(call.Prompt)+1)

	hasSystem := false
	for _, msg := range call.Prompt {
		if msg.Role == yuzu.MessageRoleSystem {
			hasSystem = true
			existingText := ""
			if len(msg.Content) > 0 {
				if textPart, ok := msg.Content[0].(yuzu.TextPart); ok {
					existingText = textPart.Text
				}
			}
			enhancedPrompt = append(enhancedPrompt, yuzu.NewSystemMessage(existingText+"\n\n"+schemaInstruction))
		} else {
			enhancedPrompt = append(enhancedPrompt, msg)
		}
	}

	if !hasSystem {
		enhancedPrompt = append(yuzu.Prompt{yuzu.NewSystemMessage(schemaInstruction)}, call.Prompt...)
	}

	request := objectFallbackCall(call)
	request.Prompt = enhancedPrompt
	return request, nil
}

func objectParseError(err error, usage yuzu.Usage, finish yuzu.FinishReason) error {
	if failure, ok := errors.AsType[*yuzu.NoObjectGeneratedError](err); ok {
		failure.Usage = usage
		failure.FinishReason = finish
	}
	return err
}

// generateObjectWithTool is a helper for providers without native JSON mode.
// It converts the schema to a tool definition, forces the model to call it,
// and extracts the tool's input as the structured output.
func generateObjectWithTool(
	ctx context.Context,
	model yuzu.LanguageModel,
	call yuzu.ObjectCall,
) (*yuzu.ObjectResponse, error) {
	request, _ := objectToolCall(call)
	resp, err := model.Generate(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("tool-based generation failed: %w", err)
	}

	toolCalls := resp.Content.ToolCalls()
	if len(toolCalls) == 0 {
		return nil, &yuzu.NoObjectGeneratedError{
			RawText:      resp.Content.Text(),
			ParseError:   fmt.Errorf("no tool call generated"),
			Usage:        resp.Usage,
			FinishReason: resp.FinishReason,
		}
	}

	toolCall := toolCalls[0]

	obj, err := schema.ParseAndValidateWithRepair(ctx, toolCall.Input, call.Schema, call.RepairText)

	if err != nil {
		return nil, objectParseError(err, resp.Usage, resp.FinishReason)
	}

	return &yuzu.ObjectResponse{
		Object:           obj,
		RawText:          toolCall.Input,
		Usage:            resp.Usage,
		FinishReason:     resp.FinishReason,
		Warnings:         resp.Warnings,
		ProviderMetadata: resp.ProviderMetadata,
	}, nil
}

// generateObjectWithText is a helper for providers without tool or JSON mode support.
// It adds the schema to the system prompt and parses the text response as JSON.
// This is a fallback for older models or simple providers.
func generateObjectWithText(
	ctx context.Context,
	model yuzu.LanguageModel,
	call yuzu.ObjectCall,
) (*yuzu.ObjectResponse, error) {
	request, err := objectTextCall(call, call.Schema)
	if err != nil {
		return nil, err
	}
	resp, err := model.Generate(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("text-based generation failed: %w", err)
	}

	textContent := resp.Content.Text()
	if textContent == "" {
		return nil, &yuzu.NoObjectGeneratedError{
			RawText:      "",
			ParseError:   fmt.Errorf("no text content in response"),
			Usage:        resp.Usage,
			FinishReason: resp.FinishReason,
		}
	}

	obj, err := schema.ParseAndValidateWithRepair(ctx, textContent, call.Schema, call.RepairText)

	if err != nil {
		if nogErr, ok := errors.AsType[*schema.ParseError](err); ok {
			return nil, &yuzu.NoObjectGeneratedError{
				RawText:         nogErr.RawText,
				ParseError:      nogErr.ParseError,
				ValidationError: nogErr.ValidationError,
				Usage:           resp.Usage,
				FinishReason:    resp.FinishReason,
			}
		}
		return nil, err
	}

	return &yuzu.ObjectResponse{
		Object:           obj,
		RawText:          textContent,
		Usage:            resp.Usage,
		FinishReason:     resp.FinishReason,
		Warnings:         resp.Warnings,
		ProviderMetadata: resp.ProviderMetadata,
	}, nil
}

// streamObjectWithTool is a helper for providers without native JSON streaming.
// It uses streaming tool calls to extract and parse the structured output progressively.
func streamObjectWithTool(
	ctx context.Context,
	model yuzu.LanguageModel,
	call yuzu.ObjectCall,
) (yuzu.ObjectStreamResponse, error) {
	request, toolName := objectToolCall(call)
	stream, err := model.Stream(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("tool-based streaming failed: %w", err)
	}

	return readObjectStream(ctx, stream, call, toolName), nil
}

// streamObjectWithText is a helper for providers without tool or JSON streaming support.
// It adds the schema to the system prompt and parses the streamed text as JSON progressively.
func streamObjectWithText(
	ctx context.Context,
	model yuzu.LanguageModel,
	call yuzu.ObjectCall,
) (yuzu.ObjectStreamResponse, error) {
	request, err := objectTextCall(call, schema.ToMap(call.Schema))
	if err != nil {
		return nil, err
	}
	stream, err := model.Stream(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("text-based streaming failed: %w", err)
	}

	return readObjectStream(ctx, stream, call, ""), nil
}

// readObjectStream adapts text and forced-tool responses to the same JSON stream.
func readObjectStream(ctx context.Context, stream yuzu.StreamResponse, call yuzu.ObjectCall, toolName string) yuzu.ObjectStreamResponse {
	return func(yield func(yuzu.ObjectStreamPart) bool) {
		var object objectStream
		var done yuzu.ObjectStreamPart
		var terminal, sawToolCall bool
		var toolID string

		for part := range stream {
			switch part.Type {
			case yuzu.StreamPartTypeTextDelta:
				if toolID == "" && !sawToolCall && !object.append(part.Delta, call, yield) {
					return
				}
			case yuzu.StreamPartTypeToolInputStart:
				if toolName != "" && part.ToolCallName == toolName && toolID == "" {
					toolID = part.ID
					object.replace("")
				}
			case yuzu.StreamPartTypeToolInputDelta:
				if toolID != "" && part.ID == toolID && !object.append(part.Delta, call, yield) {
					return
				}
			case yuzu.StreamPartTypeToolCall:
				if toolName != "" && part.ToolCallName == toolName && !sawToolCall {
					object.replace(part.ToolCallInput)
					sawToolCall = true
				}
			case yuzu.StreamPartTypeError:
				yield(yuzu.ObjectStreamPart{Type: yuzu.ObjectStreamPartTypeError, Error: part.Error})
				return
			case yuzu.StreamPartTypeFinish:
				terminal, done.Usage, done.FinishReason = true, part.Usage, part.FinishReason
			case yuzu.StreamPartTypeWarnings:
				done.Warnings = part.Warnings
			}
			if !part.ProviderMetadata.IsZero() {
				done.ProviderMetadata = part.ProviderMetadata
			}
		}

		if terminal && toolID != "" && !sawToolCall && (done.FinishReason == yuzu.FinishReasonStop || done.FinishReason == yuzu.FinishReasonToolCalls) {
			yield(yuzu.ObjectStreamPart{Type: yuzu.ObjectStreamPartTypeError, Error: &yuzu.NoObjectGeneratedError{
				RawText: object.raw.String(), ParseError: fmt.Errorf("no tool call generated"),
				Usage: done.Usage, FinishReason: done.FinishReason,
			}})
			return
		}
		object.finish(ctx, call, terminal, done, yield)
	}
}
