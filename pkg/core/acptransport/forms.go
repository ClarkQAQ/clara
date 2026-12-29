// Package acptransport supports ACP stdio subprocesses, session-scoped forms and MCP connections.
package acptransport

import (
	"bytes"
	"encoding/json"
	"io"
)

// SessionOutput copies the session ID from MetaKey into the form request.
// ACP SDK v0.13.5 does not serialize session scope on form requests. Supply the
// standard field on the wire, keeping the metadata copy for SDK-based clients
// whose decoder also lacks the field.
type SessionOutput struct {
	io.Writer
	MetaKey string
}

func (w SessionOutput) Write(data []byte) (int, error) {
	if !bytes.Contains(data, []byte(`"elicitation/create"`)) {
		return w.Writer.Write(data)
	}
	var envelope struct {
		JSONRPC string                     `json:"jsonrpc"`
		ID      json.RawMessage            `json:"id"`
		Method  string                     `json:"method"`
		Params  map[string]json.RawMessage `json:"params"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Method != "elicitation/create" || envelope.Params["sessionId"] != nil {
		return w.Writer.Write(data)
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(envelope.Params["_meta"], &meta) != nil || meta[w.MetaKey] == nil {
		return w.Writer.Write(data)
	}
	envelope.Params["sessionId"] = meta[w.MetaKey]
	out, err := json.Marshal(envelope)
	if err != nil {
		return 0, err
	}
	if _, err = w.Writer.Write(append(out, '\n')); err != nil {
		return 0, err
	}
	return len(data), nil
}
