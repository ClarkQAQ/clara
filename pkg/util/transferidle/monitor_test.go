package transferidle

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleProgressAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, m := Start(t.Context(), 2*time.Second)
		defer m.Stop()
		other, second := Start(t.Context(), 2*time.Second)
		defer second.Stop()
		r := m.ReadCloser(io.NopCloser(strings.NewReader("abc")))
		for range 3 {
			time.Sleep(time.Second)
			if _, err := io.CopyN(m.Writer(io.Discard), r, 1); err != nil || ctx.Err() != nil {
				t.Fatalf("active transfer failed: %v, %v", err, ctx.Err())
			}
		}
		if !errors.Is(context.Cause(other), context.DeadlineExceeded) {
			t.Fatal("another transfer extended an idle one")
		}
		time.Sleep(time.Second)
		if _, err := r.Read(make([]byte, 1)); err != io.EOF {
			t.Fatal(err)
		}
		_, _ = m.Writer(io.Discard).Write(nil)
		time.Sleep(time.Second)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal("zero-byte I/O extended the timeout")
		}
		if err := r.Close(); err != nil || !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatal("close lost idle timeout")
		}
	})
}

func TestMonitorParentAndCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx, m := Start(parent, time.Minute)
		cancel()
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Fatal("parent cancellation lost")
		}
		m.Stop()
		ctx, m = Start(t.Context(), 0)
		time.Sleep(time.Hour)
		if ctx.Err() != nil {
			t.Fatal("unexpected idle timeout")
		}
		_ = m.ReadCloser(io.NopCloser(strings.NewReader(""))).Close()
		if ctx.Err() == nil {
			t.Fatal("close did not cancel")
		}
		ctx, m = Start(t.Context(), time.Second)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(m.Progress)
		}
		wg.Go(m.Stop)
		wg.Wait()
		time.Sleep(time.Hour)
		if !errors.Is(context.Cause(ctx), context.Canceled) {
			t.Fatal("monitor restarted after stop")
		}
	})
}

func TestUploadTimeoutScope(t *testing.T) {
	ctx := WithUploadTimeout(t.Context(), time.Minute)
	if UploadTimeout(ctx, time.Second) != time.Minute || Timeout(ctx, time.Second) != time.Second {
		t.Fatal("upload timeout changed an unrelated transfer")
	}
	channel := WithTimeout(ctx, 2*time.Minute)
	if UploadTimeout(channel, time.Second) != 2*time.Minute || UploadTimeout(t.Context(), time.Second) != time.Second {
		t.Fatal("channel and ordinary requests must keep their own timeout")
	}
}
