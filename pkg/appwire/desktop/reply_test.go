package desktop

import (
	"errors"
	"testing"

	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

func TestDesktopListingRejectsGapsAndTruncation(t *testing.T) {
	entries := []corefs.Entry{{Name: "item"}}
	for _, frame := range []appwire.DesktopResponse{
		{Offset: 0}, {Offset: 2}, {Offset: 1, More: true}, {Offset: 1, Entries: entries},
		{Offset: 1, Error: "missing status"}, {Offset: 1, More: true, Entries: entries, Code: errs.CodeInternal},
	} {
		reply := NewReply(appwire.DesktopRequest{Method: "list.stream"})
		if reply.Accept(appwire.DesktopResponse{More: true, Entries: entries}) || !reply.Accept(frame) {
			t.Fatalf("did not reject %+v", frame)
		}
		if result := <-reply.Done(); result.Code == "" || len(result.Entries) > 0 {
			t.Fatalf("returned partial directory: %+v", result)
		}
	}
}

func TestDesktopOutputChecksFinalOffset(t *testing.T) {
	for _, size := range []int64{3, 5} {
		r := NewReply(appwire.DesktopRequest{Method: "exec", OutputChunks: true})
		if r.Accept(appwire.DesktopResponse{More: true, Data: []byte("abc")}) {
			t.Fatal("accepted an intermediate frame as final")
		}
		if !r.Accept(appwire.DesktopResponse{Offset: size}) {
			t.Fatal("missing final response")
		}
		got := <-r.Done()
		if got.Output != "abc" || (got.Code == "") != (size == 3) {
			t.Fatalf("incorrect completion at %d: %+v", size, got)
		}
	}
}

func TestDesktopOutputMalformedFrames(t *testing.T) {
	for _, frame := range []appwire.DesktopResponse{
		{Offset: 3, More: true, Code: "invalid", Data: []byte("more")},
		{Offset: 3, More: true, Data: []byte("more"), Error: "interrupted"},
		{Offset: 3, Error: "missing status"},
		{Offset: 3, More: true},
		{Offset: 3, More: true, Data: []byte("more"), Output: "mixed output"},
		{Offset: 3, Output: "silent legacy fallback"},
		{Offset: 3, Data: []byte("missed data")},
	} {
		r := NewReply(appwire.DesktopRequest{Method: "exec", OutputChunks: true})
		r.Accept(appwire.DesktopResponse{More: true, Data: []byte("abc")})
		if !r.Accept(frame) {
			t.Fatal("malformed frame did not terminate the request")
		}
		got := <-r.Done()
		if got.Code == "" || got.Output != "abc" || !r.Incomplete() || (r.Interrupted() != nil) != frame.More {
			t.Fatalf("malformed outcome %+v: %+v", got, r)
		}
	}
}

func TestReplyInterruptPreservesDeliveredOutput(t *testing.T) {
	r := NewReply(appwire.DesktopRequest{Method: "exec", OutputChunks: true})
	result := appwire.DesktopResponse{ID: 27}
	data := make([]byte, appwire.DesktopChunkSize+1)
	disconnect := errors.New("disconnected")
	err := EmitOutput(result.ID, &result, data, func(frame appwire.DesktopResponse) error {
		if frame.ID != result.ID {
			t.Fatalf("wrong id %d", frame.ID)
		}
		if frame.Offset != 0 {
			return disconnect
		}
		if r.Accept(frame) {
			t.Fatal("accepted a partial response")
		}
		return nil
	})
	if !errors.Is(err, disconnect) || result.Offset != appwire.DesktopChunkSize {
		t.Fatalf("offset=%d err=%v", result.Offset, err)
	}
	select {
	case <-r.Ready():
	default:
		t.Fatal("output not signaled")
	}
	r.Interrupt(err)
	response := <-r.Done()
	if len(response.Output) != appwire.DesktopChunkSize || string(r.Output()) != response.Output || !errors.Is(r.Interrupted(), disconnect) {
		t.Fatalf("output=%d err=%v", len(response.Output), r.Interrupted())
	}
}

func TestReplyListingKeepsBatchesInOrder(t *testing.T) {
	r := NewReply(appwire.DesktopRequest{Method: "list.stream"})
	final := appwire.DesktopResponse{ID: 7}
	for _, batch := range [][]corefs.Entry{{{Name: "a"}}, nil, {{Name: "b"}, {Name: "c"}}} {
		err := EmitEntries(final.ID, &final, batch, func(frame appwire.DesktopResponse) error {
			if frame.ID != final.ID || r.Accept(frame) {
				t.Fatalf("invalid batch %#v", frame)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !r.Accept(final) {
		t.Fatal("missing final response")
	}
	got := <-r.Done()
	if got.Code != "" || got.Offset != 3 || len(got.Entries) != 3 || got.Entries[0].Name != "a" || got.Entries[2].Name != "c" {
		t.Fatalf("listing %#v", got)
	}
}
