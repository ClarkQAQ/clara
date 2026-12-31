package relay

import (
	"context"
	"io"
	"net/http"
)

type conversationTitleRequest struct{}

// WithConversationTitleRequest selects the caller's deadline for an internal title request.
func WithConversationTitleRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, conversationTitleRequest{}, true)
}

type handlerTransport struct{ handler http.Handler }

func (t handlerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(beginFailureRequest(request.Context()))
	reader, writer := io.Pipe()
	result := make(chan *http.Response, 1)
	body := &transportBody{PipeReader: reader, cancel: cancel}
	local := &transportWriter{header: make(http.Header), writer: writer, result: result, body: body}
	go func() {
		defer writer.Close()
		if request.Body != nil {
			defer request.Body.Close()
		}
		t.handler.ServeHTTP(local, request.WithContext(ctx))
		if ctx.Err() == nil {
			local.Flush()
		}
	}()
	select {
	case response := <-result:
		if err := ctx.Err(); err != nil {
			_ = body.Close()
			return nil, err
		}
		response.Request = request
		return response, nil
	case <-ctx.Done():
		_ = body.Close()
		return nil, ctx.Err()
	}
}

type transportBody struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (b *transportBody) Close() error { b.cancel(); return b.PipeReader.Close() }

type transportWriter struct {
	header http.Header
	writer *io.PipeWriter
	result chan<- *http.Response
	body   io.ReadCloser
	status int
}

func (w *transportWriter) Header() http.Header { return w.header }
func (w *transportWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.result <- &http.Response{StatusCode: status, Status: http.StatusText(status), Header: w.header.Clone(), Body: w.body, ContentLength: -1}
}
func (w *transportWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
}
func (w *transportWriter) Write(value []byte) (int, error) { w.Flush(); return w.writer.Write(value) }
