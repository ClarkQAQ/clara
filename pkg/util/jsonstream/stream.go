// Package jsonstream frames a JSON header followed by an optional binary stream.
package jsonstream

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
)

// Encode returns a newline-terminated JSON header followed by body, without
// reading or taking ownership of body.
func Encode(header any, body io.Reader) (io.Reader, error) {
	data, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	line := bytes.NewReader(append(data, '\n'))
	if body == nil {
		return line, nil
	}
	return io.MultiReader(line, body), nil
}

// Decode parses one header. Read the remaining stream through the returned
// reader so that bytes buffered past the newline are preserved.
func Decode(src io.Reader, header any) (io.Reader, error) {
	reader := bufio.NewReader(src)
	data, err := reader.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, header); err != nil {
		return nil, err
	}
	return reader, nil
}
