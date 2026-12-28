package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	yuzu "clara/pkg/model"
	"clara/pkg/model/internal/wire"
	"github.com/stretchr/testify/require"
)

func TestResponsesCodeModeRequestAndReplay(t *testing.T) {
	t.Parallel()
	source := "// @options: {\"timeout_ms\":1000}\nreturn await tools.read({path:\"猫\"})"
	schema := map[string]any{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string"}}}
	call := yuzu.Call{
		Tools:      []yuzu.Tool{yuzu.FunctionTool{Name: "codemode", InputSchema: schema}, yuzu.FunctionTool{Name: "read"}},
		ToolChoice: new(yuzu.SpecificToolChoice("codemode")),
		Prompt: yuzu.Prompt{
			{Role: yuzu.MessageRoleAssistant, Content: []yuzu.MessagePart{
				yuzu.ToolCallPart{ToolCallID: "script", ToolName: "codemode", Input: openai.CodeModeArguments(source)},
				yuzu.ToolCallPart{ToolCallID: "other", ToolName: "read", Input: "{}"},
			}},
			{Role: yuzu.MessageRoleTool, Content: []yuzu.MessagePart{
				yuzu.ToolResultPart{ToolCallID: "script", Output: yuzu.ToolResultOutputContentMedia{
					Data: "YQ==", MediaType: "image/png", Text: "image",
					AdditionalImages: []yuzu.ToolImage{{Data: "Yg==", MediaType: "image/jpeg"}},
				}},
				yuzu.ToolResultPart{ToolCallID: "other", Output: yuzu.ToolResultOutputContentText{Text: "ordinary"}},
			}},
		},
	}
	for model, custom := range map[string]bool{"gpt-5": true, "gpt-5.4-mini": true, "openai/gpt-5.3-codex": true, "gpt-6": true, "gpt-5-chat-latest": true, "gpt-4.1": false, "deepseek": false, "unknown": false} {
		t.Run(model, func(t *testing.T) {
			lm := testResponsesLM()
			lm.modelID = model
			params, warnings, err := lm.prepareParams(call)
			require.NoError(t, err)
			require.Empty(t, warnings)
			data, err := json.Marshal(params)
			require.NoError(t, err)
			var wire struct {
				Tools, Input []map[string]any
				Choice       map[string]any `json:"tool_choice"`
			}
			require.NoError(t, json.Unmarshal(data, &wire))
			require.Len(t, wire.Input, 4)
			require.Equal(t, "completed", wire.Input[0]["status"])
			require.Equal(t, "completed", wire.Input[1]["status"])
			require.Equal(t, "function", wire.Tools[1]["type"])
			require.Equal(t, "function_call", wire.Input[1]["type"])
			require.Equal(t, "function_call_output", wire.Input[3]["type"])
			require.Equal(t, "script", wire.Input[2]["call_id"])
			items := wire.Input[2]["output"].([]any)
			require.Len(t, items, 3)
			require.Equal(t, "image", items[0].(map[string]any)["text"])
			for i, url := range []string{"data:image/png;base64,YQ==", "data:image/jpeg;base64,Yg=="} {
				part := items[i+1].(map[string]any)
				require.Equal(t, "input_image", part["type"])
				require.Equal(t, url, part["image_url"])
			}
			if custom {
				require.Equal(t, "custom", wire.Tools[0]["type"])
				require.Equal(t, "custom", wire.Choice["type"])
				require.Equal(t, "lark", wire.Tools[0]["format"].(map[string]any)["syntax"])
				require.NotContains(t, wire.Tools[0], "parameters")
				require.Equal(t, "custom_tool_call", wire.Input[0]["type"])
				require.Equal(t, source, wire.Input[0]["input"])
				require.Equal(t, "custom_tool_call_output", wire.Input[2]["type"])
			} else {
				require.Equal(t, "function", wire.Tools[0]["type"])
				require.Equal(t, "function", wire.Choice["type"])
				require.Equal(t, schema, wire.Tools[0]["parameters"])
				require.Equal(t, "function_call", wire.Input[0]["type"])
				require.Equal(t, openai.CodeModeArguments(source), wire.Input[0]["arguments"])
				require.Equal(t, "function_call_output", wire.Input[2]["type"])
			}
		})
	}
}

func TestResponsesCodeModeGenerateAndStream(t *testing.T) {
	t.Parallel()
	// The raw program may itself be JSON and must not be treated as an envelope.
	const source = `{"code":"source"}`
	item := fmt.Sprintf(`{"type":"custom_tool_call","id":"ctc_1","name":"codemode","call_id":"call_a","input":%q}`, source)
	resource := strings.Replace(reasoningStreamResponse, `"output":[]`, `"output":[`+item+`]`, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Stream bool }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(resource))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.created","response":` + reasoningStreamResponse + `}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"ctc_1","type":"custom_tool_call","name":"codemode","call_id":"call_a","input":""}}`,
			fmt.Sprintf(`{"type":"response.custom_tool_call_input.delta","output_index":0,"item_id":"ctc_1","delta":%q}`, source[:4]),
			fmt.Sprintf(`{"type":"response.custom_tool_call_input.delta","output_index":0,"item_id":"ctc_1","delta":%q}`, source[4:]),
			fmt.Sprintf(`{"type":"response.custom_tool_call_input.done","output_index":0,"item_id":"ctc_1","input":%q}`, source),
			`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`,
			`{"type":"response.completed","response":` + resource + `}`,
		} {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType(event), event)
		}
	}))
	t.Cleanup(server.Close)
	lm := reasoningProvider(t, server)
	call := yuzu.Call{Prompt: prompt(), Tools: []yuzu.Tool{yuzu.FunctionTool{Name: "codemode"}}}
	response, err := lm.Generate(t.Context(), call)
	require.NoError(t, err)
	require.Equal(t, yuzu.FinishReasonToolCalls, response.FinishReason)
	require.Len(t, response.Content, 1)
	tc, ok := yuzu.AsContentType[yuzu.ToolCallContent](response.Content[0])
	require.True(t, ok)
	require.Equal(t, "call_a", tc.ToolCallID)
	require.Equal(t, source, openai.CodeModeSource(tc.Input))
	stream, err := lm.Stream(t.Context(), call)
	require.NoError(t, err)
	var seen strings.Builder
	var starts, ends, calls int
	for p := range stream {
		switch p.Type {
		case yuzu.StreamPartTypeToolInputStart:
			starts++
		case yuzu.StreamPartTypeToolInputDelta:
			seen.WriteString(p.Delta)
		case yuzu.StreamPartTypeToolInputEnd:
			ends++
		case yuzu.StreamPartTypeToolCall:
			calls++
			require.Equal(t, "call_a", p.ID)
			require.Equal(t, "codemode", p.ToolCallName)
			require.Equal(t, tc.Input, p.ToolCallInput)
		case yuzu.StreamPartTypeError:
			t.Fatal(p.Error)
		}
	}
	require.Equal(t, tc.Input, seen.String())
	require.Equal(t, []int{1, 1, 1}, []int{starts, ends, calls})
}

func TestResponsesCodeModeHistoryScope(t *testing.T) {
	t.Parallel()
	history := yuzu.Prompt{
		{Role: yuzu.MessageRoleAssistant, Content: []yuzu.MessagePart{yuzu.ToolCallPart{ToolCallID: "prev", ToolName: "codemode", Input: "text(1)"}}},
		{Role: yuzu.MessageRoleTool, Content: []yuzu.MessagePart{yuzu.ToolResultPart{ToolCallID: "prev", Output: yuzu.ToolResultOutputContentText{Text: "1"}}}},
		{Role: yuzu.MessageRoleAssistant, Content: []yuzu.MessagePart{yuzu.ToolCallPart{ToolCallID: "prev", ToolName: "read", Input: "{}"}}},
		{Role: yuzu.MessageRoleTool, Content: []yuzu.MessagePart{yuzu.ToolResultPart{ToolCallID: "prev", Output: yuzu.ToolResultOutputContentText{Text: "ok"}}}},
	}
	m := testResponsesLM()
	m.modelID = "gpt-5"
	for _, custom := range []bool{true, false} {
		call := yuzu.Call{Prompt: history, Tools: []yuzu.Tool{yuzu.FunctionTool{Name: "read"}}}
		if custom {
			call.Tools = append(call.Tools, yuzu.FunctionTool{Name: "codemode"})
		}
		params, _, err := m.prepareParams(call)
		require.NoError(t, err)
		items := params.Input.OfInputItemList
		require.Len(t, items, 4)
		if custom {
			require.Equal(t, "text(1)", items[0].OfCustomToolCall.Input)
			require.NotNil(t, items[1].OfCustomToolCallOutput)
		} else {
			require.Equal(t, openai.CodeModeArguments("text(1)"), items[0].OfFunctionCall.Arguments)
			require.NotNil(t, items[1].OfFunctionCallOutput)
		}
		require.NotNil(t, items[3].OfFunctionCallOutput)
	}
	chat, warnings := DefaultToPrompt(history, "", "")
	require.Empty(t, warnings)
	require.Equal(t, openai.CodeModeArguments("text(1)"), chat[0].OfAssistant.ToolCalls[0].OfFunction.Function.Arguments)
	require.False(t, yuzu.SupportsCodeModeSource("openai/gpt-5.3-codex", "https://openrouter.ai/api/v1"))
}

func TestCodeModeResumeReplaysOnlyModelCalls(t *testing.T) {
	t.Parallel()
	const script = `{"code":"return await tools.request_user_input({})"}`
	history := yuzu.Prompt{
		yuzu.NewUserMessage("ask"),
		{Role: yuzu.MessageRoleAssistant, Content: []yuzu.MessagePart{
			yuzu.ReasoningPart{ItemID: "rs_1", Encrypted: new("encrypted"), Text: "original"},
			yuzu.ToolCallPart{ToolCallID: "model", ToolName: "codemode", Input: script},
		}},
		{Role: yuzu.MessageRoleTool, Content: []yuzu.MessagePart{
			yuzu.ToolResultPart{ToolCallID: "model", Output: yuzu.ToolResultOutputContentText{Text: "waiting"}},
		}},
		yuzu.NewUserMessage("answer"),
		{Role: yuzu.MessageRoleAssistant, Content: []yuzu.MessagePart{
			yuzu.ToolCallPart{ToolCallID: "local", ToolName: "codemode", Input: script},
		}},
		{Role: yuzu.MessageRoleTool, Content: []yuzu.MessagePart{
			yuzu.ToolResultPart{ToolCallID: "local", Output: yuzu.ToolResultOutputContentText{Text: "saved result"},
				ClientMetadata: `{"script_resumed":true,"script_store":{"private":123}}`},
		}},
	}
	before, err := json.Marshal(history)
	require.NoError(t, err)
	for _, custom := range []bool{false, true} {
		items, warnings := toResponsesPrompt(history, responsesPromptOptions{customCodeMode: custom})
		require.Empty(t, warnings)
		require.Len(t, items, 6)
		require.Equal(t, "encrypted", items[1].OfReasoning.EncryptedContent.Value)
		if custom {
			require.Equal(t, "model", items[2].OfCustomToolCall.CallID)
			require.NotNil(t, items[3].OfCustomToolCallOutput)
		} else {
			require.Equal(t, "model", items[2].OfFunctionCall.CallID)
			require.Equal(t, "model", items[3].OfFunctionCallOutput.CallID.Value)
		}
		require.Equal(t, "answer", items[4].OfMessage.Content.OfInputItemContentList[0].OfInputText.Text)
		require.Equal(t, openai.EasyInputMessageRoleUser, items[5].OfMessage.Role)
		resume := items[5].OfMessage.Content.OfInputItemContentList[0].OfInputText.Text
		require.Contains(t, resume, "<codemode_resume>")
		require.Contains(t, resume, script)
		require.Contains(t, resume, "saved result")
		require.NotContains(t, resume, "private")
	}
	chat, warnings := DefaultToPrompt(history, "", "")
	require.Empty(t, warnings)
	require.Len(t, chat, 5)
	require.Equal(t, "model", chat[1].OfAssistant.ToolCalls[0].OfFunction.ID)
	require.Equal(t, "model", chat[2].OfTool.ToolCallID)
	require.Equal(t, "answer", chat[3].OfUser.Content.OfString.Value)
	require.Contains(t, chat[4].OfUser.Content.OfString.Value, "saved result")
	after, err := json.Marshal(history)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestResponsesCodeModeStreamBoundaries(t *testing.T) {
	t.Parallel()
	const source = "return \"中文\\n<&>🙂\""
	args := openai.CodeModeArguments(source)
	item := func(event, kind, value string) string {
		field := "input"
		if kind == "function_call" {
			field = "arguments"
		}
		return fmt.Sprintf(`{"type":"response.output_item.%s","output_index":0,"item":{"id":"item","type":"%s","name":"codemode","call_id":"call","%s":%q}}`, event, kind, field, value)
	}
	add := item("added", "custom_tool_call", "return ")
	done := item("done", "custom_tool_call", source)
	delta := `{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"\"中文"}`
	closeInput := fmt.Sprintf(`{"type":"response.custom_tool_call_input.done","output_index":0,"input":%q}`, source)
	for _, tc := range []struct {
		name   string
		events []string
		failed bool
	}{
		{"done only", []string{done}, false},
		{"source suffix", []string{add, delta, done}, false},
		{"source confirmed twice", []string{add, delta, closeInput, done}, false},
		{"missing item input", []string{add, delta, closeInput, item("done", "custom_tool_call", "")}, false},
		{"JSON fallback", []string{item("added", "function_call", ""), fmt.Sprintf(`{"type":"response.function_call_arguments.done","output_index":0,"arguments":%q}`, args), item("done", "function_call", "")}, false},
		{"source replaced", []string{add, delta, item("done", "custom_tool_call", "throw 0")}, true},
		{"input after close", []string{add, closeInput, delta, done}, true},
		{"unfinished", []string{add, delta, closeInput}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range append(tc.events, `{"type":"response.completed","response":`+reasoningStreamResponse+`}`) {
					_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType(event), event)
				}
			}))
			defer server.Close()
			stream, err := reasoningProvider(t, server).Stream(t.Context(), yuzu.Call{Prompt: prompt(), Tools: []yuzu.Tool{yuzu.FunctionTool{Name: "codemode"}}})
			require.NoError(t, err)
			var deltas strings.Builder
			var calls []string
			var failed bool
			for p := range stream {
				switch p.Type {
				case yuzu.StreamPartTypeToolInputDelta:
					deltas.WriteString(p.Delta)
				case yuzu.StreamPartTypeToolCall:
					calls = append(calls, p.ToolCallInput)
				case yuzu.StreamPartTypeError:
					failed = true
				}
			}
			require.Equal(t, tc.failed, failed)
			if failed {
				require.Empty(t, calls)
				return
			}
			require.Equal(t, []string{args}, calls)
			require.Equal(t, args, deltas.String())
		})
	}
}
