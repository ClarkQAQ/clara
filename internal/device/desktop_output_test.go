package device

import (
	"testing"

	"clara/pkg/appwire"
)

func TestDesktopOutputChecksFinalOffset(t *testing.T) {
	for _, size := range []int64{3, 5} {
		r := desktopReply{stream: true, done: make(chan appwire.DesktopResponse, 1)}
		if r.accept(appwire.DesktopResponse{More: true, Data: []byte("abc")}) {
			t.Fatal("accepted an intermediate frame as final")
		}
		if !r.accept(appwire.DesktopResponse{Offset: size}) {
			t.Fatal("missing final response")
		}
		got := <-r.done
		if got.Output != "abc" || (got.Code == "") != (size == 3) {
			t.Fatalf("incorrect completion at %d: %+v", size, got)
		}
	}
}

func TestDesktopOutputMalformedFrames(t *testing.T) {
	for _, frame := range []appwire.DesktopResponse{
		{Offset: 3, More: true, Code: "invalid", Data: []byte("more")},
		{Offset: 3, More: true},
		{Offset: 3, Output: "silent legacy fallback"},
		{Offset: 3, Data: []byte("missed data")},
	} {
		r := desktopReply{stream: true, done: make(chan appwire.DesktopResponse, 1), output: []byte("abc")}
		if !r.accept(frame) {
			t.Fatal("malformed frame did not terminate the request")
		}
		got := <-r.done
		if got.Code == "" || got.Output != "abc" || !r.incomplete || (r.interrupted != nil) != frame.More {
			t.Fatalf("malformed outcome %+v: %+v", got, r)
		}
	}
}
