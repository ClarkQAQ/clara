package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestContentWireCompatibility(t *testing.T) {
	for _, tt := range []struct {
		value any
		wire  string
	}{
		{TextContent{Text: "ok"}, `{"type":"text","data":{"text":"ok","provider_metadata":{}}}`},
		{ReasoningContent{ProviderMetadata: ProviderMetadata{ResponseID: "resp"}}, `{"type":"reasoning","data":{"text":"","provider_metadata":{"response_id":"resp"}}}`},
		{FileContent{Data: []byte{}}, `{"type":"file","data":{"media_type":"","data":"","provider_metadata":{}}}`},
		{SourceContent{SourceType: SourceTypeURL, ID: "s"}, `{"type":"source","data":{"source_type":"url","id":"s","provider_metadata":{}}}`},
		{ToolCallContent{ToolCallID: "c", ToolName: "tool", ParentToolCallID: "parent", ScriptID: "s", Invalid: true, ValidationError: errors.New("bad")}, `{"type":"tool-call","data":{"tool_call_id":"c","tool_name":"tool","input":"","provider_executed":false,"provider_metadata":{},"invalid":true,"validation_error":"bad"}}`},
		{ToolResultContent{StopTurn: true}, `{"type":"tool-result","data":{"tool_call_id":"","tool_name":"","result":null,"provider_executed":false,"provider_metadata":{}}}`},
		{TextPart{Text: "hello", Phase: "final"}, `{"type":"text","data":{"text":"hello","provider_options":{}}}`},
		{ReasoningPart{ItemID: "r", Encrypted: new("x")}, `{"type":"reasoning","data":{"text":"","item_id":"r","encrypted":"x","provider_options":{}}}`},
		{FilePart{}, `{"type":"file","data":{"filename":"","data":null,"media_type":"","provider_options":{}}}`},
		{ToolCallPart{Input: "{}"}, `{"type":"tool-call","data":{"tool_call_id":"","tool_name":"","input":"{}","provider_executed":false,"provider_options":{}}}`},
		{ToolResultPart{Output: ToolResultOutputContentError{Error: errors.New("oops")}}, `{"type":"tool-result","data":{"tool_call_id":"","output":{"type":"error","data":{"error":"oops"}},"provider_executed":false,"provider_options":{}}}`},
		{ToolResultOutputContentText{Text: "text"}, `{"type":"text","data":{"text":"text"}}`},
		{ToolResultOutputContentError{}, `{"type":"error","data":{"error":""}}`},
		{ToolResultOutputContentMedia{Data: "YQ==", MediaType: "image/png"}, `{"type":"media","data":{"data":"YQ==","media_type":"image/png"}}`},
		{FunctionTool{Name: "f", OutputSchema: json.RawMessage("{}")}, `{"type":"function","data":{"name":"f","description":"","input_schema":null,"provider_options":{}}}`},
		{ProviderDefinedTool{ID: "p"}, `{"type":"provider-defined","data":{"id":"p","name":"","args":null}}`},
	} {
		t.Run(reflect.TypeOf(tt.value).Name(), func(t *testing.T) {
			check := func(v any) {
				t.Helper()
				got, err := json.Marshal(v)
				if err != nil || string(got) != tt.wire {
					t.Fatalf("got %s (%v), want %s", got, err, tt.wire)
				}
			}
			check(tt.value)
			data := []byte(tt.wire)
			var decoded any
			var err error
			switch tt.value.(type) {
			case MessagePart:
				decoded, err = UnmarshalMessagePart(data)
			case Content:
				decoded, err = UnmarshalContent(data)
			case ToolResultOutputContent:
				decoded, err = UnmarshalToolResultOutputContent(data)
			case Tool:
				decoded, err = UnmarshalTool(data)
			}
			if err != nil || reflect.TypeOf(decoded) != reflect.TypeOf(tt.value) {
				t.Fatalf("decoded %T: %v", decoded, err)
			}
			check(decoded)
		})
	}
}

func TestDecodeContentReuse(t *testing.T) {
	text := TextPart{Phase: "kept", Text: "prior"}
	if err := json.Unmarshal([]byte(`{"type":"text","data":{"text":42}}`), &text); err == nil || text.Text != "prior" {
		t.Fatalf("invalid input: %+v %v", text, err)
	}
	if err := json.Unmarshal([]byte(`{"type":"text","data":{}}`), &text); err != nil || text.Text != "" || text.Phase != "kept" {
		t.Fatalf("reuse: %+v %v", text, err)
	}
	if v, err := UnmarshalContent([]byte(`{"type":"unknown"}`)); v != nil || err == nil {
		t.Fatalf("unknown: %v %v", v, err)
	}
	for _, data := range []string{"", "null"} {
		if v, err := UnmarshalToolResultOutputContent([]byte(data)); v != nil || err != nil {
			t.Fatalf("empty output: %v %v", v, err)
		}
	}
	var m Message
	if err := json.Unmarshal([]byte(`{"role":"user","content":[{"type":"text","data":{"text":"old","extra":true}}]}`), &m); err != nil || len(m.Content) != 1 || m.Content[0].(TextPart).Text != "old" {
		t.Fatalf("history: %+v %v", m, err)
	}
}
