package telegram

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/transferidle"
	"github.com/gotd/td/bin"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestTelegramFileFailureByStage(t *testing.T) {
	stall := func(ctx context.Context, _ context.CancelFunc) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, test := range []struct {
		name, stage, reason string
		fail                func(context.Context, context.CancelFunc) error
		want                error
		elapsed             time.Duration
		authLost            bool
		customTimeouts      bool
	}{
		{name: "upload timeout", stage: "upload", reason: "reason=network_timeout", fail: stall,
			want: wire.ErrAttachmentUnavailable, elapsed: runtimesettings.DefaultLimits().HTTPTimeout},
		{name: "custom upload timeout", stage: "upload", reason: "reason=network_timeout", fail: stall,
			want: wire.ErrAttachmentUnavailable, elapsed: 110 * time.Second, customTimeouts: true},
		{name: "custom publish timeout", stage: "publish", reason: "reason=network_timeout", fail: stall,
			elapsed: 82 * time.Second, customTimeouts: true},
		{name: "rejected part", stage: "upload", reason: "rpc_error=FILE_PART_SIZE_INVALID", want: wire.ErrAttachmentUnavailable,
			fail: func(context.Context, context.CancelFunc) error { return tgerr.New(400, "FILE_PART_SIZE_INVALID") }},
		{name: "revoked session", stage: "upload", reason: "rpc_error=SESSION_REVOKED", want: wire.ErrUnavailable, authLost: true,
			fail: func(context.Context, context.CancelFunc) error { return tgerr.New(401, "SESSION_REVOKED") }},
		{name: "transport closed before session", stage: "upload", reason: "reason=canceled", want: wire.ErrUnavailable,
			fail: func(context.Context, context.CancelFunc) error { return context.Canceled }},
		{name: "transport reset during write", stage: "upload", reason: "reason=connection_reset", want: wire.ErrUnavailable,
			fail: func(context.Context, context.CancelFunc) error { return syscall.ECONNRESET }},
		{name: "worker canceled", stage: "upload", reason: "reason=canceled", want: wire.ErrUnavailable,
			fail: func(ctx context.Context, cancel context.CancelFunc) error {
				cancel()
				return ctx.Err()
			}},
		{name: "publish confirmation timeout", stage: "publish", reason: "reason=network_timeout", fail: stall, elapsed: runtimesettings.DefaultLimits().HTTPTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				session, endSession := context.WithCancelCause(t.Context())
				defer endSession(nil)
				var logs bytes.Buffer
				var uploads, publishes int
				api := tg.NewClient(gotd.InvokeFunc(func(ctx context.Context, request bin.Encoder, result bin.Decoder) error {
					switch request.(type) {
					case *tg.UploadSaveFilePartRequest:
						uploads++
						if test.stage == "upload" {
							return test.fail(ctx, cancel)
						}
						var buf bin.Buffer
						if err := (&tg.BoolTrue{}).Encode(&buf); err != nil {
							return err
						}
						return result.Decode(&buf)
					case *tg.MessagesSendMediaRequest:
						publishes++
						return test.fail(ctx, cancel)
					default:
						t.Fatalf("unexpected request %T", request)
						return nil
					}
				}))
				conn := &connection{context: session, cancel: endSession, self: &tg.User{ID: 42}, api: api, hashes: emptyHashes{}}
				adapter := &Adapter{active: conn, log: slog.New(slog.NewTextHandler(&logs, nil))}
				if test.customTimeouts {
					ctx = transferidle.WithTimeout(ctx, 110*time.Second)
					adapter.options.Limits = func() runtimesettings.Limits {
						return runtimesettings.Limits{HTTPTimeout: 82 * time.Second}
					}
				}
				file := wire.File{Name: "private.txt", Body: []byte("data"), Type: wire.AttachmentFile}
				started := time.Now()
				err := adapter.ForPeer("10").(wire.FileSender).SendFile(ctx, wire.SendOptions{}, file)
				if err == nil || test.want != nil && !errors.Is(err, test.want) {
					t.Fatalf("SendFile returned %v, want %v", err, test.want)
				}
				if test.want == nil && (errors.Is(err, wire.ErrAttachmentUnavailable) || errors.Is(err, wire.ErrUnavailable) || errors.Is(err, wire.ErrQuoteUnavailable)) {
					t.Fatalf("publish failure must keep the outcome unknown, got %v", err)
				}
				wantPublishes := 0
				if test.stage == "publish" {
					wantPublishes = 1
				}
				if uploads != 1 || publishes != wantPublishes || conn.authLost.Load() != test.authLost || time.Since(started) != test.elapsed {
					t.Fatalf("uploads %d, publishes %d, auth lost %v, elapsed %s", uploads, publishes, conn.authLost.Load(), time.Since(started))
				}
				if output := logs.String(); !strings.Contains(output, "stage="+test.stage) || !strings.Contains(output, test.reason) ||
					!strings.Contains(output, "file_bytes=4") || strings.Contains(output, file.Name) {
					t.Fatalf("unexpected diagnostics: %s", output)
				}
			})
		})
	}
}

func TestTelegramIdleOnlyTracksNewProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, idle := transferidle.Start(t.Context(), 3*time.Second)
		defer idle.Stop()
		progress := &uploadProgress{idle: idle}
		for _, n := range []int64{5, 10, 5, 10} {
			time.Sleep(time.Second)
			if err := progress.Chunk(ctx, uploader.ProgressState{Uploaded: n}); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if context.Cause(ctx) != context.DeadlineExceeded {
			t.Fatal("stale confirmations extended upload")
		}
	})
}
