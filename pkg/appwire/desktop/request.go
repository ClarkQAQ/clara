package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"sync"

	"clara/pkg/appwire"
	"clara/pkg/util/errs"
)

// Command keeps legacy exec frames when they fit and negotiates larger commands
// before any frame is dispatched. The old connector read at most two chunks.
func Command(req appwire.DesktopRequest, chunked bool) (appwire.DesktopRequest, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return appwire.DesktopRequest{}, err
	}
	if len(data) <= appwire.DesktopChunkSize {
		return req, nil
	}
	if !chunked {
		// Reserve space for a connection-local uint64 ID and the JSON terminator.
		if len(data)+len("18446744073709551615") <= 2*appwire.DesktopChunkSize {
			return req, nil
		}
		return appwire.DesktopRequest{}, errs.New(errs.CodeUnsupported, "Command not sent. Update Clara Code on the device to receive large commands.")
	}
	return appwire.DesktopRequest{ID: req.ID, Method: "exec.chunks", OutputChunks: req.OutputChunks, Data: data}, nil
}

// DecodeCommand restores a negotiated command only after its final frame.
func DecodeCommand(frame appwire.DesktopRequest) (appwire.DesktopRequest, error) {
	var req appwire.DesktopRequest
	if err := json.Unmarshal(frame.Data, &req); err != nil || req.Method != "exec" {
		return appwire.DesktopRequest{}, errs.New(errs.CodeInvalidArgument, "Invalid command frames.")
	}
	req.ID = frame.ID
	return req, nil
}

// Frames splits a request into wire frames. A non-nil body replaces Data and
// reuses its read buffer on each iteration. Only clean EOF ends an upload.
func Frames(ctx context.Context, req appwire.DesktopRequest, body io.Reader) iter.Seq2[appwire.DesktopRequest, error] {
	return func(yield func(appwire.DesktopRequest, error) bool) {
		r := req
		data := r.Data
		if body != nil {
			buffer := uploadBuffers.Get().(*[appwire.DesktopChunkSize]byte)
			defer uploadBuffers.Put(buffer)
			data = buffer[:]
		}
		for {
			if body == nil {
				n := min(len(data), appwire.DesktopChunkSize)
				r.Data, data = data[:n], data[n:]
				r.More = len(data) != 0
			} else {
				var err error
				r.Data, r.More, err = readFrame(ctx, body, data)
				if err != nil {
					yield(appwire.DesktopRequest{}, err)
					return
				}
			}
			if !yield(r, nil) || !r.More {
				return
			}
		}
	}
}

var uploadBuffers = sync.Pool{New: func() any { return new([appwire.DesktopChunkSize]byte) }}

// Only a clean EOF may finish a write. UnexpectedEOF from the source must abort it.
func readFrame(ctx context.Context, body io.Reader, buffer []byte) ([]byte, bool, error) {
	var size int
	for size < len(buffer) {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		n, err := body.Read(buffer[size:])
		size += n
		if err == io.EOF {
			return buffer[:size], false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return buffer, true, nil
}

// Requests receives interleaved uploads and terminal requests on one connection.
// Use from a single reader loop and Reset on pause or disconnect.
type Requests struct {
	uploads  map[uint64]*io.PipeWriter
	messages map[uint64][]byte
}

// Receive returns true once per request when the caller should start work.
// A non-nil upload includes the first frame. Read and close it concurrently
// with subsequent calls to Receive, even if opening the destination fails.
func (q *Requests) Receive(r appwire.DesktopRequest) (appwire.DesktopRequest, io.ReadCloser, bool) {
	if r.Method == "write" {
		if w := q.uploads[r.ID]; w != nil {
			if len(r.Data) > 0 {
				_, _ = w.Write(r.Data)
			}
			if !r.More {
				delete(q.uploads, r.ID)
				_ = w.Close()
			}
			return r, nil, false
		}
		if r.More {
			if q.uploads == nil {
				q.uploads = make(map[uint64]*io.PipeWriter)
			}
			pipe, writer := io.Pipe()
			q.uploads[r.ID] = writer
			body := io.MultiReader(bytes.NewReader(r.Data), pipe)
			r.Data = nil
			return r, &upload{body, pipe}, true
		}
	}
	if r.Method == "terminal" || r.Method == "terminal.read" || r.Method == "exec.chunks" {
		if r.More {
			if q.messages == nil {
				q.messages = make(map[uint64][]byte)
			}
			q.messages[r.ID] = append(q.messages[r.ID], r.Data...)
			return r, nil, false
		}
		if previous, ok := q.messages[r.ID]; ok {
			r.Data = append(previous, r.Data...)
			delete(q.messages, r.ID)
		}
	}
	return r, nil, true
}

func (q *Requests) Cancel(id uint64) {
	delete(q.messages, id)
	if w := q.uploads[id]; w != nil {
		_ = w.CloseWithError(context.Canceled)
		delete(q.uploads, id)
	}
}

func (q *Requests) Reset() {
	clear(q.messages)
	for id := range q.uploads {
		q.Cancel(id)
	}
}

type upload struct {
	io.Reader
	pipe *io.PipeReader
}

func (u *upload) Close() error {
	// A failed destination must still consume the upload before sending a
	// response. Otherwise a following frame could start a second write.
	_, _ = io.Copy(io.Discard, u.pipe)
	return u.pipe.Close()
}
