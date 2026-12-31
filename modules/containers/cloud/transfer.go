package container

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"clara/internal/selected/containers/cloud/node"
	"clara/pkg/util/transferidle"
)

// A transfer owns one operation, never the shared connection. Stop tracking
// uploads at EOF so receiver-side sync, verification and commit can finish.
func (s *Service) transfer(ctx context.Context, client node.Client, q node.Request, src io.Reader) (node.Reply, error) {
	if transferidle.Owned(ctx) {
		return client.Call(ctx, q, src)
	}
	timeout := s.blobs.Limits().HTTPTimeout
	if src != nil {
		idle := transferidle.UploadTimeout(ctx, timeout)
		call, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		watch, monitor := transferidle.Start(ctx, idle)
		defer monitor.Stop()
		stop := context.AfterFunc(watch, func() { cancel(context.Cause(watch)) })
		defer stop()
		upload := uploadReader{monitor.Reader(src), stop}
		out, err := client.Call(call, q, upload)
		if cause := context.Cause(call); cause != nil {
			err = errors.Join(cause, err)
		}
		return out, err
	}
	idle := transferidle.Timeout(ctx, timeout)
	// Opening a file is part of its first read. Building an export archive is
	// separate work and can legitimately take longer than the idle timeout.
	call, cancel := context.WithCancelCause(ctx)
	var timer *time.Timer
	if q.Op == "read" && idle > 0 {
		timer = time.AfterFunc(idle, func() { cancel(context.DeadlineExceeded) })
	}
	out, err := client.Call(call, q, nil)
	if timer != nil && !timer.Stop() {
		cancel(context.DeadlineExceeded)
	}
	if cause := context.Cause(call); cause != nil {
		err = errors.Join(cause, err)
	}
	if err != nil || out.Body == nil {
		cancel(nil)
		if out.Body != nil {
			_ = out.Body.Close()
			out.Body = nil
		}
		return out, err
	}
	body := out.Body
	out.Body = &downloadReader{Reader: body, ctx: call, idle: idle, close: sync.OnceValue(func() error {
		cancel(nil)
		return body.Close()
	})}
	return out, nil
}

type uploadReader struct {
	io.Reader
	stop func() bool
}

func (r uploadReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		r.stop()
	}
	return n, err
}

type downloadReader struct {
	io.Reader
	ctx   context.Context
	idle  time.Duration
	close func() error
}

func (r *downloadReader) Close() error { return r.close() }

func (r *downloadReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return transferidle.During(r.ctx, r.idle, func() { _ = r.Close() }, func() (int, error) { return r.Reader.Read(p) })
}
