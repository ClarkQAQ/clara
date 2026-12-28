package relay

import (
	"encoding/json"
	"fmt"
	"io"

	openai "clara/pkg/model/internal/wire"
)

// ResponseEvents validates and reassembles one Responses stream.
type ResponseEvents = openai.ResponseEvents

// AggregateResponses reads a forced-streaming Responses call as one JSON response.
// The caller owns the reader and must close it on return.
func AggregateResponses(r io.Reader) ([]byte, error) {
	return readResponses(r, nil)
}

type fields = map[string]json.RawMessage

func stringField(raw json.RawMessage) string {
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func readResponses(r io.Reader, emit func(fields) error) ([]byte, error) {
	decoder := openai.NewResponsesDecoder(io.NopCloser(r))
	for decoder.Next() {
		var frame fields
		if err := json.Unmarshal(decoder.Event().Data, &frame); err != nil {
			return nil, err
		}
		if emit != nil {
			if err := emit(frame); err != nil {
				return nil, err
			}
		}
		switch stringField(frame["type"]) {
		case "response.completed", "response.incomplete":
			return frame["response"], nil
		case "response.failed":
			var result fields
			_ = json.Unmarshal(frame["response"], &result)
			return nil, responseError(result)
		case "error", "":
			return nil, responseError(frame)
		}
	}
	if err := decoder.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("responses: missing terminal event: %w", io.ErrUnexpectedEOF)
}

func responseError(data fields) error {
	var nested fields
	if json.Unmarshal(data["error"], &nested) == nil && nested != nil {
		data = nested
	}
	return fmt.Errorf("responses: upstream failure %s %s", stringField(data["code"]), stringField(data["message"]))
}
