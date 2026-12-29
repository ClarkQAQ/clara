package tui

import (
	"slices"
	"sync/atomic"
	"testing"
)

func TestDecoderSplitInput(t *testing.T) {
	var d Decoder
	var keys []Key
	emit := func(k Key) { keys = append(keys, k) }
	data := []byte("界\x1b[D\x1b[200~a\n文\x1b[C\x1b[201~\x0f\x1b")
	for i := range data {
		d.Feed(data[i:i+1], false, emit)
	}
	expected := []Key{{Code: "text", Text: "界"}, {Code: "left"}, {Code: "paste", Text: "a\n文\x1b[C"}, {Code: "ctrl-o"}}
	if !slices.Equal(keys, expected) {
		t.Fatalf("keys = %+v", keys)
	}
	d.Feed(nil, true, emit)
	if !slices.Equal(keys, append(expected, Key{Code: "escape"})) {
		t.Fatalf("after timeout = %+v", keys)
	}
}

func TestDecoderDetachRestoresKeys(t *testing.T) {
	var raw atomic.Bool
	raw.Store(true)
	d := Decoder{raw: &raw}
	var keys []Key
	emit := func(k Key) { keys = append(keys, k) }
	data := []byte("界\x1b[C\x1d\x1b[D")
	d.Feed(data[:1], false, emit)
	d.Feed(data[1:], false, emit)
	expected := []Key{{Code: "terminal", Text: "界\x1b[C"}, {Code: "detach"}, {Code: "left"}}
	if raw.Load() || !slices.Equal(keys, expected) {
		t.Fatalf("raw=%v keys=%+v", raw.Load(), keys)
	}
}
