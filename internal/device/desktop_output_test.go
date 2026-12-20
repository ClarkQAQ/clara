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
