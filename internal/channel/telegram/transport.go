package telegram

import (
	"context"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/clock"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/transport"

	"clara/pkg/util/transferidle"
)

// In gotd v0.161.0 only the MTProto ping loop uses a one-minute ticker.
// Its 15-second pong deadline is not exposed in telegram.Options. Keep the
// library clock for ACKs, salt refresh, retries and message IDs. The adapter
// sends regular pings with the live request timeout instead.
const pingInterval = time.Minute

type telegramClock struct{ clock.Clock }

func (c telegramClock) Ticker(d time.Duration) clock.Ticker {
	ticker := c.Clock.Ticker(d)
	if d == pingInterval {
		ticker.Stop()
	}
	return ticker
}

func (c *connection) heartbeat(ctx context.Context, ping func(context.Context) error) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		probe, cancel := context.WithTimeout(ctx, c.options.limits().HTTPTimeout)
		err := ping(probe)
		cancel()
		// An in-flight request has its own, possibly longer, deadline. Its
		// progress cannot be inferred from the outcome of an unrelated ping.
		if err != nil && ctx.Err() == nil && c.active.Load() == 0 {
			c.cancel(err)
			return
		}
	}
}

func (c *connection) request(next tg.Invoker) gotd.InvokeFunc {
	return func(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
		c.active.Add(1)
		defer c.active.Add(-1)
		if !transferidle.Owned(ctx) {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.options.limits().HTTPTimeout)
			defer cancel()
		}
		return next.Invoke(ctx, in, out)
	}
}

type cancelResolver struct{ dcs.Resolver }

func (r cancelResolver) Primary(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	return cancellableTransport(r.Resolver.Primary(ctx, dc, list))
}

func (r cancelResolver) MediaOnly(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	return cancellableTransport(r.Resolver.MediaOnly(ctx, dc, list))
}

func (r cancelResolver) CDN(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	return cancellableTransport(r.Resolver.CDN(ctx, dc, list))
}

// gotd samples the deadline only at entry to Send/Recv. A rolling idle
// timeout cancels the context without setting a fixed socket deadline.
// Interrupt partial frames by closing that transport. A canceled request
// still in the write queue must leave the current writer alone.
type cancelTransport struct {
	transport.Conn
	writing chan struct{}
}

func cancellableTransport(conn transport.Conn, err error) (transport.Conn, error) {
	if err != nil {
		return nil, err
	}
	return &cancelTransport{Conn: conn, writing: make(chan struct{}, 1)}, nil
}

func (c *cancelTransport) Send(ctx context.Context, b *bin.Buffer) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case c.writing <- struct{}{}:
	}
	defer func() { <-c.writing }()
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	return c.Conn.Send(ctx, b)
}

func (c *cancelTransport) Recv(ctx context.Context, b *bin.Buffer) error {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	return c.Conn.Recv(ctx, b)
}
