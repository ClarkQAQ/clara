package jsonstream

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestHeaderAndBinaryTail(t *testing.T) {
	for _, header := range []string{"line\nbreak", strings.Repeat("ab", 5000)} {
		body := []byte{0, 10, 255, 1}
		stream, err := Encode(header, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		frame, err := io.ReadAll(stream)
		if err != nil {
			t.Fatal(err)
		}
		var decoded string
		tail, err := Decode(bytes.NewReader(frame), &decoded)
		if err != nil || decoded != header {
			t.Fatalf("header length %d: %v", len(decoded), err)
		}
		data, err := io.ReadAll(tail)
		if err != nil || !bytes.Equal(data, body) {
			t.Fatalf("tail %x: %v", data, err)
		}
	}
}

func TestHeaderOnlyAndInvalid(t *testing.T) {
	stream, err := Encode(42, nil)
	if err != nil {
		t.Fatal(err)
	}
	var header int
	tail, err := Decode(stream, &header)
	if err != nil || header != 42 {
		t.Fatalf("header %d: %v", header, err)
	}
	if data, err := io.ReadAll(tail); err != nil || len(data) != 0 {
		t.Fatalf("tail %x: %v", data, err)
	}
	for _, invalid := range []string{"42", "x\n"} {
		if _, err := Decode(strings.NewReader(invalid), &header); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}
