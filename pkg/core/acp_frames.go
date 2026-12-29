package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"

	sdk "github.com/coder/acp-go-sdk"
)

// ACPFrameCapability negotiates output framing below the ordinary JSON-RPC
// dispatch layer. Clients without it continue to receive standard ACP lines.
const ACPFrameCapability = "dev.claracode/frameChunks"
const acpChunkMethod = "_dev.claracode/frame"

type acpFrame struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  struct {
		Offset int    `json:"offset"`
		Bytes  int    `json:"bytes"`
		Data   []byte `json:"data"`
	} `json:"params"`
}

// The SDK serializes complete newline-terminated messages under its write
// lock. Fragments of a message therefore never interleave with another one.
type acpFrameWriter struct {
	io.Writer
	server *ACPServer
}

func (w acpFrameWriter) Write(line []byte) (int, error) {
	// The unpatched v0.13.5 scanner disconnects at a 10 MiB line.
	if len(line) < 10<<20 || w.server.ClientCapabilities().Meta[ACPFrameCapability] != true {
		return w.Writer.Write(line)
	}
	f := acpFrame{JSONRPC: "2.0", Method: acpChunkMethod}
	f.Params.Bytes = len(line)
	enc := json.NewEncoder(w.Writer)
	for offset := 0; offset < len(line); {
		// 4 MiB of raw JSON leaves room for Base64 and envelope fields.
		n := min(len(line)-offset, 4<<20)
		f.Params.Offset = offset
		f.Params.Data = line[offset : offset+n]
		if err := enc.Encode(f); err != nil {
			return offset, err
		}
		offset += n
	}
	return len(line), nil
}

type acpFrameReader struct {
	input *bufio.Reader
	data  []byte
}

func newACPFrameReader(r io.Reader) *acpFrameReader {
	return &acpFrameReader{input: bufio.NewReader(r)}
}

func (r *acpFrameReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		var err error
		r.data, err = r.readFrame()
		if err != nil {
			return 0, err
		}
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		r.data = nil
	}
	return n, nil
}

// Withhold incomplete frames from the SDK. A scanner can otherwise dispatch
// a syntactically valid prefix at EOF even when its final fragment was lost.
func (r *acpFrameReader) readFrame() ([]byte, error) {
	var buf bytes.Buffer
	total := 0
	for {
		line, err := r.input.ReadBytes('\n')
		if err != nil && (err != io.EOF || len(line) == 0) {
			if err == io.EOF && total != 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		var f acpFrame
		if !bytes.Contains(line, []byte(acpChunkMethod)) || json.Unmarshal(line, &f) != nil || f.Method != acpChunkMethod {
			if total != 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return line, nil
		}
		part := f.Params
		if part.Offset != buf.Len() || total != 0 && part.Bytes != total || len(part.Data) == 0 || part.Bytes < buf.Len() || len(part.Data) > part.Bytes-buf.Len() {
			return nil, errors.New("acp: invalid frame offset or length")
		}
		total = part.Bytes
		buf.Write(part.Data)
		if buf.Len() == total {
			if bytes.IndexByte(buf.Bytes(), '\n') != total-1 {
				return nil, errors.New("acp: invalid frame line ending")
			}
			return buf.Bytes(), nil
		}
	}
}

// ACPTextPage leaves room for six-byte JSON escapes, including in clients
// using the original SDK. The page size does not cap the complete text.
const ACPTextPage = 1 << 20

func acpUpdateText(update *sdk.SessionUpdate) **sdk.ContentBlockText {
	switch {
	case update.AgentMessageChunk != nil:
		item := *update.AgentMessageChunk
		update.AgentMessageChunk = &item
		return &item.Content.Text
	case update.AgentThoughtChunk != nil:
		item := *update.AgentThoughtChunk
		update.AgentThoughtChunk = &item
		return &item.Content.Text
	case update.UserMessageChunk != nil:
		item := *update.UserMessageChunk
		update.UserMessageChunk = &item
		return &item.Content.Text
	}
	return nil
}
