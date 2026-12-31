package telegram

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/transferidle"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/clock"
	"github.com/gotd/td/tg"
)

func TestTelegramHeartbeatAndProtocolTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		var timeout atomic.Int64
		timeout.Store(int64(31 * time.Second))
		c := &connection{cancel: cancel, options: Options{Limits: func() runtimesettings.Limits {
			return runtimesettings.Limits{HTTPTimeout: time.Duration(timeout.Load())}
		}}}
		cl := telegramClock{clock.System}
		ack, salt, ping := cl.Ticker(15*time.Second), cl.Ticker(time.Hour), cl.Ticker(pingInterval)
		defer ack.Stop()
		defer salt.Stop()
		defer ping.Stop()
		timer := cl.Timer(pingInterval)
		defer timer.Stop()
		c.active.Add(1)
		var count atomic.Int32
		go c.heartbeat(ctx, func(probe context.Context) error {
			count.Add(1)
			<-probe.Done()
			return probe.Err()
		})
		time.Sleep(92 * time.Second)
		synctest.Wait()
		if ctx.Err() != nil || count.Load() != 1 {
			t.Fatal("a missed pong interrupted a live transfer")
		}
		select {
		case <-ping.C():
			t.Fatal("gotd heartbeat was not replaced")
		default:
		}
		select {
		case <-ack.C():
		default:
			t.Fatal("gotd ACK ticker was disabled")
		}
		select {
		case <-timer.C():
		default:
			t.Fatal("one-minute timers were disabled")
		}
		c.active.Add(-1)
		timeout.Store(int64(45 * time.Second))
		time.Sleep(72 * time.Second)
		if ctx.Err() != nil {
			t.Fatal("ping ignored the increased timeout")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) || count.Load() != 2 {
			t.Fatal("idle broken connection did not recover")
		}
		time.Sleep(time.Hour)
		select {
		case <-salt.C():
		default:
			t.Fatal("salt refresh was disabled")
		}
	})
}

type blockedTransport struct {
	closed chan struct{}
	close  sync.Once
}

func (c *blockedTransport) Send(context.Context, *bin.Buffer) error {
	<-c.closed
	return io.ErrClosedPipe
}
func (c *blockedTransport) Recv(context.Context, *bin.Buffer) error {
	<-c.closed
	return io.ErrClosedPipe
}
func (c *blockedTransport) Close() error { c.close.Do(func() { close(c.closed) }); return nil }

func TestTelegramCancellationInterruptsBlockedIO(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, read := range []bool{true, false} {
			raw := &blockedTransport{closed: make(chan struct{})}
			tr, err := cancellableTransport(raw, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, idle := transferidle.Start(t.Context(), time.Second)
			done := make(chan error, 1)
			if read {
				go func() { done <- tr.Recv(ctx, &bin.Buffer{}) }()
			} else {
				go func() { done <- tr.Send(ctx, &bin.Buffer{}) }()
				synctest.Wait()
				cancelled, stop := context.WithCancel(t.Context())
				stop()
				if err := tr.Send(cancelled, &bin.Buffer{}); !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			time.Sleep(time.Millisecond * 900)
			select {
			case <-raw.closed:
				t.Fatal("unrelated cancellation interrupted the active stream")
			default:
			}
			idle.Progress()
			time.Sleep(time.Millisecond * 900)
			select {
			case <-raw.closed:
				t.Fatal("write retained the original deadline")
			default:
			}
			time.Sleep(time.Millisecond * 100)
			if err := <-done; !errors.Is(err, io.ErrClosedPipe) || context.Cause(ctx) != context.DeadlineExceeded {
				t.Fatal("blocked frame did not cancel")
			}
			idle.Stop()
		}
	})
}

func TestTelegramQuoteDownloadIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &connection{options: Options{Limits: func() runtimesettings.Limits { return runtimesettings.Limits{HTTPTimeout: time.Second} }}}
		c.download = func(ctx context.Context, _ int, _ tg.InputFileLocationClass, w io.Writer) error {
			for range 3 {
				time.Sleep(2 * time.Second)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if _, err := io.WriteString(w, "ab"); err != nil {
					return err
				}
			}
			return nil
		}
		media := &tg.MessageMediaDocument{Document: &tg.Document{ID: 1, Size: 6}}
		quote, err := c.collectQuote(transferidle.WithTimeout(t.Context(), 3*time.Second), &tg.MessageReplyHeader{ReplyMedia: media}, nil)
		if err != nil || len(quote.Files) != 1 || string(quote.Files[0].Body) != "ababab" {
			t.Fatalf("quote = %+v, %v", quote, err)
		}
		if _, err = c.downloadAttachment(t.Context(), attachment{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("another binding inherited the quote timeout")
		}
	})
}
