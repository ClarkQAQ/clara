package channel

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTelegramSharedCursorResumesAfterRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service, cfg := pairingService(t, "", nil)
	offsets := make(chan int64, 10)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123,"username":"test_bot"}}`))
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			var input struct{ Offset int64 }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
				return
			}
			offsets <- input.Offset
			if input.Offset == 0 {
				_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":190,"message":{"message_id":7,"chat":{"id":17,"type":"private"},"text":"unbound chat"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	cfg.TelegramAPIBase = fixture.URL
	cfg.WeComBotID, cfg.WeComSecret = "", ""
	check := func(want int64, verify func()) {
		t.Helper()
		worker, err := New(service.database, nil, nil, cfg, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		workerCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); worker.Run(workerCtx) }()
		defer func() { stop(); <-done }()
		select {
		case offset := <-offsets:
			if offset != want {
				t.Fatalf("Telegram polled offset %d, want %d", offset, want)
			}
		case <-ctx.Done():
			t.Fatal("Telegram Bot did not poll")
		}
		if verify != nil {
			verify()
		}
	}
	check(0, func() {
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for {
			state, err := service.database.ChannelBotState.Get(ctx, "telegram:123")
			if err == nil && state.Cursor == "191" {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("Telegram cursor was not saved: %v %v", state, err)
			case <-ticker.C:
			}
		}
	})
	cfg.TelegramBotToken = "123:" + strings.Repeat("b", 25)
	check(191, nil)
}
