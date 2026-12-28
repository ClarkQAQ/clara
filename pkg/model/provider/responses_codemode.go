package provider

import (
	"encoding/json"
	"fmt"
	"strings"

	yuzu "clara/pkg/model"
	openai "clara/pkg/model/internal/wire"
)

// The grammar preserves the options line and the remainder of the script.
// JavaScript parsing and option validation belong to the execution engine.
const codeModeGrammar = `start: SOURCE | OPTIONS NEWLINE SOURCE
OPTIONS: /[ \t]*\/\/ @options:[^\r\n]*/
NEWLINE: /\r?\n/
SOURCE: /[\s\S]+/`

func codeModeTool(description string) openai.ToolUnionParam {
	return openai.ToolUnionParam{OfCustom: &openai.CustomToolParam{
		Type: "custom", Name: "codemode",
		Description: openai.NewOpt(description + openai.CodeModeSourceHint),
		Format: openai.CustomToolInputFormatUnionParam{OfGrammar: &openai.CustomToolInputFormatGrammarParam{
			Type: "grammar", Syntax: "lark", Definition: codeModeGrammar,
		}},
	}}
}

func responsesCallArguments(item openai.ResponseOutputItemUnion) string {
	if item.Type == "custom_tool_call" {
		return openai.CodeModeArguments(item.Input)
	}
	return item.Arguments.OfString
}

type ongoingToolCall struct {
	toolName, toolCallID string
	custom, closed       bool
	source               strings.Builder
}

func startToolCall(item openai.ResponseOutputItemUnion, yield func(yuzu.StreamPart) bool) (*ongoingToolCall, bool) {
	tc := &ongoingToolCall{toolName: item.Name, toolCallID: item.CallID, custom: item.Type == "custom_tool_call"}
	return tc, yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeToolInputStart, ID: item.CallID, ToolCallName: item.Name})
}

func (tc *ongoingToolCall) itemInput(item openai.ResponseOutputItemUnion) string {
	if tc.custom {
		return item.Input
	}
	return item.Arguments.OfString
}

// Keep provider deltas incremental. A custom tool sends raw source while
// Clara's stream and completed call both carry the JSON argument object.
func (tc *ongoingToolCall) input(text string, final bool, yield func(yuzu.StreamPart) bool) bool {
	if final && text == "" {
		text = tc.source.String()
	}
	if tc.closed {
		if final && text == tc.source.String() {
			return true
		}
		yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeError, Error: fmt.Errorf("input changed after tool call %q closed", tc.toolCallID)})
		return false
	}
	if final {
		rest, ok := strings.CutPrefix(text, tc.source.String())
		if !ok {
			if tc.custom {
				yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeError, Error: fmt.Errorf("tool call %q changed its streamed source", tc.toolCallID)})
				return false
			}
			// Some providers reformat a function's final JSON.
			tc.source.Reset()
			tc.source.WriteString(text)
			tc.closed = true
			return true
		}
		tc.closed = true
		text = rest
	}
	if text == "" && !final {
		return true
	}
	first := tc.source.Len() == 0
	tc.source.WriteString(text)
	if tc.custom {
		encoded, _ := json.Marshal(text)
		text = string(encoded[1 : len(encoded)-1])
		if first {
			text = `{"code":"` + text
		}
		if final {
			text += `"}`
		}
	}
	return text == "" || yield(yuzu.StreamPart{Type: yuzu.StreamPartTypeToolInputDelta, ID: tc.toolCallID, Delta: text})
}

func responsesOutput(item openai.ResponseInputItemUnionParam, custom bool) openai.ResponseInputItemUnionParam {
	if !custom {
		return item
	}
	fn := item.OfFunctionCallOutput
	out := &openai.ResponseCustomToolCallOutputParam{Type: "custom_tool_call_output", CallID: fn.CallID.Value}
	out.Output.OfString = fn.Output.OfString
	for _, part := range fn.Output.OfResponseFunctionCallOutputItemArray {
		var content openai.ResponseCustomToolCallOutputOutputOutputContentListItemUnionParam
		if text := part.OfInputText; text != nil {
			content.OfInputText = &openai.ResponseInputTextParam{Text: text.Text}
		}
		if image := part.OfInputImage; image != nil {
			content.OfInputImage = &openai.ResponseInputImageParam{ImageURL: image.ImageURL, Detail: "auto"}
		}
		out.Output.OfOutputContentList = append(out.Output.OfOutputContentList, content)
	}
	return openai.ResponseInputItemUnionParam{OfCustomToolCallOutput: out}
}
