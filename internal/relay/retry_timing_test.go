package relay

import (
	"context"
	"testing"
)

func TestModelCallTiming(t *testing.T) {
	begin := func(ctx context.Context, start, wantFirst, wantFailed int64) func(int64) {
		t.Helper()
		first, failed, finish := beginModelRequest(ctx, start)
		if first != wantFirst || failed != wantFailed {
			t.Fatalf("request at %d: first start %d, failed ms %d, want %d and %d", start, first, failed, wantFirst, wantFailed)
		}
		return finish
	}
	ctx := WithModelCall(t.Context())
	begin(ctx, 100, 0, 0)(160)
	child := WithModelCall(ctx)
	begin(child, 200, 0, 0)(215)
	finish := begin(ctx, 300, 100, 60)
	begin(child, 350, 200, 15)(370)
	begin(ctx, 400, 100, 160)(425)
	finish(430)
	begin(ctx, 500, 100, 185)(550)
	begin(t.Context(), 600, 0, 0)(640)
	begin(t.Context(), 700, 0, 0)(740)
}

func TestModelCallOverlappingFinish(t *testing.T) {
	ctx := WithModelCall(t.Context())
	_, _, finish := beginModelRequest(ctx, 100)
	done := make(chan struct{})
	go func() {
		finish(340)
		close(done)
	}()
	first, failed, finishNext := beginModelRequest(ctx, 300)
	finishNext(320)
	<-done
	if first != 100 || failed != 200 {
		t.Fatalf("overlapping request: first start %d, failed ms %d", first, failed)
	}
	_, failed, _ = beginModelRequest(ctx, 400)
	if failed != 220 {
		t.Fatalf("failed ms = %d, want 220", failed)
	}
}
