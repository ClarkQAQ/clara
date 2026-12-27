package core

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"

	sdk "github.com/coder/acp-go-sdk"
)

// acp-go-sdk v0.13.5 closes the entire connection when its scanner cannot
// fit a JSON line in 10 MiB. Keep the original prompt local to this connection
// and let the SDK dispatch and cancel it using the original request and session IDs.
const acpScannerBytes = 10 << 20
const acpPromptRef = "dev.claracode/localPrompt"

type acpInput struct {
	server *ACPServer
	reader *bufio.Reader
	line   []byte
	err    error
}

func (r *acpInput) Read(dst []byte) (int, error) {
	if len(r.line) == 0 && r.err == nil {
		r.line, r.err = r.reader.ReadBytes('\n')
		if len(r.line) >= acpScannerBytes {
			r.line = r.server.shortenPrompt(r.line)
		}
	}
	n := copy(dst, r.line)
	r.line = r.line[n:]
	if len(r.line) > 0 {
		return n, nil
	}
	r.line = nil
	return n, r.err
}

func (s *ACPServer) shortenPrompt(line []byte) []byte {
	// Read the envelope separately so a malformed content block cannot hide
	// the request ID or method when params comes first on the wire.
	var request struct {
		ID     *json.RawMessage `json:"id"`
		Method string           `json:"method"`
	}
	if json.Unmarshal(line, &request) != nil || request.Method != sdk.AgentMethodSessionPrompt {
		return line
	}
	if request.ID == nil {
		return []byte{'\n'}
	}
	// The SDK cancels the previous run immediately after validation. Leave
	// prompt null on decode or validation failure so it rejects this request first.
	var original struct {
		Params sdk.PromptRequest `json:"params"`
	}
	var params sdk.PromptRequest
	var ref string
	if json.Unmarshal(line, &original) == nil && original.Params.Validate() == nil {
		params.SessionId = original.Params.SessionId
		params.Prompt = []sdk.ContentBlock{}
		if params.SessionId != "" {
			ref = rand.Text()
			params.Meta = map[string]any{acpPromptRef: ref}
		}
	}
	short, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": request.ID, "method": request.Method,
		"params": params,
	})
	if err != nil {
		return line
	}
	short = append(short, '\n')
	if ref == "" || len(short) >= acpScannerBytes {
		return short
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		if s.prompts == nil {
			s.prompts = make(map[string]sdk.PromptRequest)
		}
		s.prompts[ref] = original.Params
	}
	return short
}

func (s *ACPServer) restorePrompt(ctx context.Context, req *sdk.PromptRequest) error {
	ref, ok := req.Meta[acpPromptRef].(string)
	if !ok {
		return nil
	}
	s.mu.Lock()
	original, found := s.prompts[ref]
	delete(s.prompts, ref)
	s.mu.Unlock()
	if !found {
		return nil
	}
	if original.SessionId != req.SessionId {
		return sdk.NewInvalidParams("session ID mismatch")
	}
	*req = original
	return ctx.Err()
}
