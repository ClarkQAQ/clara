// Package node runs Podkit workspaces locally or over a reverse HTTP/2 connection.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"clara/internal/selected/containers/cloud/spec"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/httputil"
	"clara/pkg/util/jsonstream"
	"github.com/coder/websocket"
)

type Request struct {
	Op                            string
	ID                            string
	Binding                       int64
	Revision                      int64
	Node                          *spec.Node
	Instance                      *spec.Container
	Image                         *spec.Image
	Volumes                       []spec.Volume
	Path, To                      string
	Mode                          fs.FileMode
	Overwrite, Parents, Recursive bool
	Offset, Length                int64
	Manifest                      map[string]corefs.Removal
	Shell                         *shell.Spec
	Terminal                      *terminal.Request
}
type Reply struct {
	Instance    *spec.Container
	Image       *spec.Image
	Images      []string
	Entry       corefs.Entry
	Entries     []corefs.Entry
	Shell       *shell.CommandResult
	Terminal    *terminal.Frame
	Text        string
	Next        int64
	Body        io.ReadCloser `json:"-"`
	Stream      bool
	Error, Code string
}
type Client interface {
	Call(context.Context, Request, io.Reader) (Reply, error)
}

func (w *Worker) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	var q Request
	reader, err := jsonstream.Decode(r.Body, &q)
	if err != nil {
		http.Error(rw, "invalid node request", 400)
		return
	}
	reply, err := w.Call(r.Context(), q, reader)
	if err != nil {
		reply.Error = err.Error()
		for code, target := range errorCodes {
			if errors.Is(err, target) {
				reply.Code = code
				break
			}
		}
	}
	if reply.Body != nil {
		defer reply.Body.Close()
		reply.Stream = true
	}
	if json.NewEncoder(rw).Encode(reply) != nil {
		return
	}
	if reply.Body != nil {
		if err := http.NewResponseController(rw).Flush(); err != nil {
			return
		}
		if _, err := io.Copy(rw, reply.Body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

var errorCodes = map[string]error{"missing": fs.ErrNotExist, "exists": fs.ErrExist, "denied": fs.ErrPermission, "invalid": fs.ErrInvalid, "uncertain": corefs.ErrOutcomeUnknown}

type Remote struct{ Conn *http.ClientConn }
type stream struct {
	io.Reader
	io.Closer
}

func (c Remote) Call(ctx context.Context, q Request, src io.Reader) (Reply, error) {
	var out Reply
	in, err := jsonstream.Encode(q, src)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://clara-node/v1", in)
	if err != nil {
		return out, err
	}
	res, err := c.Conn.RoundTrip(req)
	if err != nil {
		return out, errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	reader, err := jsonstream.Decode(res.Body, &out)
	if err != nil {
		res.Body.Close()
		return out, errors.Join(corefs.ErrOutcomeUnknown, err)
	}
	if out.Stream {
		out.Body = stream{reader, res.Body}
	} else {
		res.Body.Close()
	}
	if out.Error != "" {
		if cause := errorCodes[out.Code]; cause != nil {
			return out, fmt.Errorf("%s: %w", out.Error, cause)
		}
		return out, errors.New(out.Error)
	}
	return out, nil
}

// Connect keeps the worker alive across transport failures. Each operation
// gets its own HTTP/2 stream, so transfers never own the control connection.
func (w *Worker) Connect(ctx context.Context, url, id, token string, report func(error)) {
	url = strings.TrimRight(url, "/") + "/api/containers/connect"
	for ctx.Err() == nil {
		ws, response, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: httputil.Client(0), HTTPHeader: http.Header{"Authorization": {"Bearer " + token}, "Clara-Node": {id}, "Clara-Protocol": {"1"}}})
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if err == nil {
			conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
			httputil.ServeReverseHTTP2(ctx, conn, w, nil)
			w.Disconnected()
			err = errors.New("container control connection closed")
		}
		if ctx.Err() != nil {
			return
		}
		report(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
