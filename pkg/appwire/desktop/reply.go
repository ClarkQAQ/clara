// Package desktop frames requests and responses for the desktop device protocol.
package desktop

import (
	"errors"

	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

// Reply assembles one request. Serialize Accept, Output and Interrupt on the
// connection lock. After Done, read Interrupted and Incomplete without a lock.
type Reply struct {
	listing     bool
	entries     []corefs.Entry
	done        chan appwire.DesktopResponse
	ready       chan struct{}
	stream      bool
	interrupted error
	incomplete  bool
	output      []byte
}

func NewReply(req appwire.DesktopRequest) *Reply {
	r := &Reply{done: make(chan appwire.DesktopResponse, 1), stream: req.OutputChunks, listing: req.Method == "list.stream"}
	if (req.Method == "exec" || req.Method == "exec.chunks") && r.stream {
		r.ready = make(chan struct{}, 1)
	}
	return r
}

func (r *Reply) Done() <-chan appwire.DesktopResponse { return r.done }
func (r *Reply) Ready() <-chan struct{}               { return r.ready }
func (r *Reply) Interrupted() error                   { return r.interrupted }
func (r *Reply) Incomplete() bool                     { return r.incomplete }

// Output returns the accepted prefix. The caller must not modify it.
func (r *Reply) Output() []byte { return r.output }

// Interrupt completes a pending request with its partial command output.
func (r *Reply) Interrupt(err error) {
	r.interrupted = err
	r.done <- appwire.DesktopResponse{Output: string(r.output)}
}

// Accept returns true at completion. The final offset also detects a
// missing last chunk even when the command itself returned exit code zero.
func (r *Reply) Accept(frame appwire.DesktopResponse) bool {
	if r.listing {
		invalidChunk := frame.More && (len(frame.Entries) == 0 || frame.Code != "" || frame.Error != "")
		invalidFinal := !frame.More && (len(frame.Entries) != 0 || frame.Error != "" && frame.Code == "")
		if frame.Offset != int64(len(r.entries)) || invalidChunk || invalidFinal {
			frame.Entries = nil
			frame.Code, frame.Error = errs.CodeInternal, "Incomplete desktop directory listing."
		} else if frame.More {
			r.entries = append(r.entries, frame.Entries...)
			return false
		} else if frame.Code == "" {
			frame.Entries = r.entries
		}
	}
	if r.stream {
		invalidChunk := frame.More && (len(frame.Data) == 0 || frame.Code != "" || frame.Error != "")
		invalidFinal := !frame.More && (len(frame.Data) != 0 || frame.Error != "" && frame.Code == "")
		if frame.Offset != int64(len(r.output)) || frame.Output != "" || invalidChunk || invalidFinal {
			frame.Code, frame.Error = errs.CodeInternal, "Incomplete desktop command output (invalid stream frame)."
			r.incomplete = true
			if frame.More {
				r.interrupted = errors.New(frame.Error)
			}
		} else if frame.More {
			r.output = append(r.output, frame.Data...)
			select {
			case r.ready <- struct{}{}:
			default:
			}
			return false
		}
		frame.Output = string(r.output)
	}
	r.done <- frame
	return true
}

// EmitOutput advances the final offset only for frames delivered successfully.
func EmitOutput(id uint64, result *appwire.DesktopResponse, data []byte, emit func(appwire.DesktopResponse) error) error {
	for len(data) > 0 {
		n := min(len(data), appwire.DesktopChunkSize)
		if err := emit(appwire.DesktopResponse{ID: id, Data: data[:n], Offset: result.Offset, More: true}); err != nil {
			return err
		}
		result.Offset += int64(n)
		data = data[n:]
	}
	return nil
}

// EmitEntries emits one directory batch and records its entry count.
func EmitEntries(id uint64, result *appwire.DesktopResponse, entries []corefs.Entry, emit func(appwire.DesktopResponse) error) error {
	if len(entries) == 0 {
		return nil
	}
	if err := emit(appwire.DesktopResponse{ID: id, Offset: result.Offset, Entries: entries, More: true}); err != nil {
		return err
	}
	result.Offset += int64(len(entries))
	return nil
}
