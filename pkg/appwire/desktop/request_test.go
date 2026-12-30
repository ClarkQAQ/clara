package desktop

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"clara/pkg/appwire"
)

func TestFramesRespectFinalEOF(t *testing.T) {
	chunk := appwire.DesktopChunkSize
	for _, size := range []int{0, chunk - 1, chunk, chunk + 1, 2 * chunk} {
		data := bytes.Repeat([]byte("a"), size)
		for _, stream := range []bool{false, true} {
			r := appwire.DesktopRequest{ID: 42, Method: "write", Data: data}
			var src io.Reader
			if stream {
				src = bytes.NewReader(data)
				r.Data = nil
			}
			var got []byte
			done := false
			for frame, err := range Frames(t.Context(), r, src) {
				if err != nil || done || frame.ID != r.ID || len(frame.Data) > chunk || frame.More && len(frame.Data) != chunk {
					t.Fatalf("size %d, streamed %v: got id=%d len=%d more=%v err=%v", size, stream, frame.ID, len(frame.Data), frame.More, err)
				}
				got = append(got, frame.Data...)
				done = !frame.More
			}
			if !done || !bytes.Equal(got, data) {
				t.Fatalf("size %d, streamed %v: completed %v received %d", size, stream, done, len(got))
			}
		}
	}
}

func TestFramesAbortedWriteHasNoCommit(t *testing.T) {
	data := make([]byte, appwire.DesktopChunkSize+1)
	for _, want := range []error{io.ErrUnexpectedEOF, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		src := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF))
		count := 0
		var failure error
		for r, err := range Frames(ctx, appwire.DesktopRequest{Method: "write"}, src) {
			if err != nil {
				failure = err
				break
			}
			if !r.More {
				t.Fatal("aborted write marked as complete")
			}
			count++
			if errors.Is(want, context.Canceled) {
				cancel()
			}
		}
		cancel()
		if count != 1 || !errors.Is(failure, want) {
			t.Fatalf("frames=%d err=%v want=%v", count, failure, want)
		}
	}
}

func TestRequestsInterleaved(t *testing.T) {
	var requests Requests
	defer requests.Reset()
	_, body, start := requests.Receive(appwire.DesktopRequest{ID: 1, Method: "write", More: true, Data: []byte("one")})
	if !start || body == nil {
		t.Fatal("missing upload")
	}
	result := make(chan string, 1)
	go func() {
		data, err := io.ReadAll(body)
		if err != nil {
			t.Errorf("upload: %v", err)
		}
		body.Close()
		result <- string(data)
	}()
	if _, _, start := requests.Receive(appwire.DesktopRequest{ID: 2, Method: "terminal", More: true, Data: []byte("abc")}); start {
		t.Fatal("partial terminal request started")
	}
	if _, _, start := requests.Receive(appwire.DesktopRequest{ID: 1, Method: "write", Data: []byte("two")}); start {
		t.Fatal("duplicate upload")
	}
	r, _, start := requests.Receive(appwire.DesktopRequest{ID: 2, Method: "terminal", Data: []byte("def")})
	if !start || string(r.Data) != "abcdef" || <-result != "onetwo" {
		t.Fatal("interleaved bytes lost")
	}
}

func TestRequestsCancelAndReset(t *testing.T) {
	var requests Requests
	for _, id := range []uint64{1, 2} {
		_, body, _ := requests.Receive(appwire.DesktopRequest{ID: id, Method: "write", More: true})
		requests.Receive(appwire.DesktopRequest{ID: id + 10, Method: "terminal", More: true, Data: []byte("old")})
		if id == 1 {
			requests.Cancel(id)
			requests.Cancel(id + 10)
		} else {
			requests.Reset()
		}
		_, err := io.ReadAll(body)
		body.Close()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("upload %d: %v", id, err)
		}
		r, _, start := requests.Receive(appwire.DesktopRequest{ID: id + 10, Method: "terminal", Data: []byte("new")})
		if !start || string(r.Data) != "new" {
			t.Fatal("canceled terminal data retained")
		}
	}
}

func TestRejectedUploadDrainsRemainder(t *testing.T) {
	var requests Requests
	defer requests.Reset()
	_, body, _ := requests.Receive(appwire.DesktopRequest{ID: 1, Method: "write", More: true, Data: []byte("a")})
	done := make(chan error, 1)
	go func() { done <- body.Close() }()
	for _, more := range []bool{true, false} {
		if _, _, start := requests.Receive(appwire.DesktopRequest{ID: 1, Method: "write", More: more, Data: []byte("b")}); start {
			t.Fatal("upload restarted")
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestChunkedCommandAndEnvironment(t *testing.T) {
	cmd := appwire.DesktopRequest{Method: "exec", ID: 4, OutputChunks: true, Command: "echo ok", Env: map[string]string{"TEXT": "value"}}
	small, err := Command(cmd, false)
	if err != nil || small.Method != "exec" {
		t.Fatalf("ordinary command: %+v %v", small, err)
	}
	cmd.Env["TEXT"] = string(bytes.Repeat([]byte("大"), appwire.DesktopChunkSize))
	cmd.Command = string(bytes.Repeat([]byte("x"), appwire.DesktopChunkSize+1))
	if _, err := Command(cmd, false); err == nil {
		t.Fatal("oversized command would reach a legacy connector")
	}
	req, err := Command(cmd, true)
	if err != nil || req.Method != "exec.chunks" || NewReply(req).Ready() == nil {
		t.Fatalf("missing chunk or stream support: %v", err)
	}
	var queue Requests
	defer queue.Reset()
	frames, starts := 0, 0
	for frame, err := range Frames(t.Context(), req, nil) {
		if err != nil || len(frame.Data) > appwire.DesktopChunkSize {
			t.Fatalf("frame: %v", err)
		}
		frames++
		final, _, start := queue.Receive(frame)
		if start == frame.More {
			t.Fatal("request started before its final frame or was lost")
		}
		if start {
			starts++
			got, err := DecodeCommand(final)
			if err != nil || got.ID != cmd.ID || got.Command != cmd.Command || got.Env["TEXT"] != cmd.Env["TEXT"] {
				t.Fatalf("command changed: %v", err)
			}
		}
	}
	if frames < 3 || starts != 1 {
		t.Fatalf("frames=%d, starts=%d", frames, starts)
	}
}
