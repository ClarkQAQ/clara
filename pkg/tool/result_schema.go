package tool

import (
	"encoding/json"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
)

// TextSchema declares a string even when its contents happen to be JSON.
func TextSchema() json.RawMessage {
	return json.RawMessage(`{"type":"string"}`)
}

// ResultSchema describes the JSON representation of a tool's script result.
// Use an explicit schema for custom marshalers and recursive types.
func ResultSchema[T any]() json.RawMessage {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[json.RawMessage](): {},
		reflect.TypeFor[[]byte]():          {Types: []string{"string", "null"}},
	}})
	if err != nil {
		panic(err)
	}
	return marshalSchema(s)
}

// UnionSchema declares alternative script result shapes.
func UnionSchema(parts ...json.RawMessage) json.RawMessage {
	return marshalSchema(map[string]any{"anyOf": parts})
}

func marshalSchema(s any) json.RawMessage {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return raw
}
