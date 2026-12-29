package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/tool/internal/tooltest"
)

type workspaceOutputProcess struct {
	Process
	remaining string
}

func (p *workspaceOutputProcess) Poll(context.Context, time.Duration) (Poll, error) {
	n := min(len(p.remaining), 32<<10)
	chunk := p.remaining[:n]
	p.remaining = p.remaining[n:]
	return Poll{Output: chunk, Running: p.remaining != ""}, nil
}

func (*workspaceOutputProcess) Close() error { return nil }

func BenchmarkWorkspaceShellOutput(b *testing.B) {
	for _, tc := range []struct{ name, raw, clean string }{
		{"Plain", "build complete, all checks passed\n", "build complete, all checks passed\n"},
		{"ANSI", "\x1b[32m检查完成🙂\x1b[0m\r\n", "检查完成🙂\n"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			count := (1 << 20) / len(tc.raw)
			raw, want := strings.Repeat(tc.raw, count), strings.Repeat(tc.clean, count)
			store := tooltest.Store{}
			ctx := core.WithToolLimits(b.Context(), core.ToolLimits{Store: store, OutputBytes: 16 << 10})
			var live int64
			ctx = core.WithToolOutput(ctx, func(offset int64, chunk string) error {
				if offset != live {
					b.Errorf("offset %d, want %d", offset, live)
				}
				live += int64(len(chunk))
				return nil
			})
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for b.Loop() {
				live = 0
				clear(store)
				result, err := Wait(ctx, &workspaceOutputProcess{remaining: raw}, 0)
				if err != nil || result.IsError || live != int64(len(want)) || store["0"] != want {
					b.Fatalf("live %d, stored %d, err %v", live, len(store["0"]), err)
				}
			}
		})
	}
}
