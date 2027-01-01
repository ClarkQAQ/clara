package runtimesettings

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/core/prompt"
	"entgo.io/ent/dialect/sql"
)

func TestUploadIdleTimeout(t *testing.T) {
	previous := uploadIdleDefault
	t.Cleanup(func() { uploadIdleDefault = previous })
	uploadIdleDefault = 0
	v := Defaults()
	for _, step := range []struct {
		key         string
		value, want time.Duration
	}{
		{"http_timeout", 0, time.Minute},
		{"http_timeout", 3 * time.Second, 3 * time.Second},
		{"upload_idle_timeout", 3 * time.Second, 3 * time.Second},
		{"http_timeout", time.Minute, 3 * time.Second},
		{"upload_idle_timeout", 25 * 24 * time.Hour, 25 * 24 * time.Hour},
		{"upload_idle_timeout", time.Nanosecond, time.Nanosecond},
		{"upload_idle_timeout", 0, time.Minute},
	} {
		if err := v.Overrides.Apply(map[string]int64{step.key: int64(step.value)}); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(v.Overrides)
		if err != nil {
			t.Fatal(err)
		}
		var saved Limits
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		v.Overrides = saved
		got := v.Limits()
		if got.UploadIdleTimeout != step.want || got.WebTimeouts()["upload_idle_timeout"] != (step.want-1).Milliseconds()+1 {
			t.Fatalf("%+v: %v", step, got.UploadIdleTimeout)
		}
	}
	if v.Overrides.UploadIdleTimeout != 0 {
		t.Fatal("reset stored an override")
	}
}

func TestUploadIdleModuleDefault(t *testing.T) {
	previous := uploadIdleDefault
	t.Cleanup(func() { uploadIdleDefault = previous })
	v := Defaults()
	uploadIdleDefault = time.Minute
	v.Overrides.HTTPTimeout = 7 * time.Second
	if v.Limits().UploadIdleTimeout != time.Minute || v.Overrides.UploadIdleTimeout != 0 {
		t.Fatal("fixed default was lost when HTTP changed")
	}
	v.Overrides.UploadIdleTimeout = time.Minute
	uploadIdleDefault = 2 * time.Hour
	if v.Limits().UploadIdleTimeout != time.Minute {
		t.Fatal("explicit override was lost when the module changed")
	}
	if err := v.Overrides.Apply(map[string]int64{"upload_idle_timeout": 0}); err != nil || v.Limits().UploadIdleTimeout != 2*time.Hour {
		t.Fatal("reset did not restore the module default", err)
	}
	uploadIdleDefault = 0
	if v.Limits().UploadIdleTimeout != v.Overrides.HTTPTimeout {
		t.Fatal("removing module did not restore HTTP inheritance")
	}
}

func TestLimitSettings(t *testing.T) {
	v := Defaults()
	l := v.Limits()
	if l.PDFBytes != 128<<20 || l.TextBytes != 128<<20 || l.AnswerBytes != 32<<10 || l.MessageBytes != 512<<10 || l.ToolTimeout != 10*time.Minute || l.HTTPTimeout != time.Minute || l.ModelRequestBytes != 32<<20 || l.OutputBytes != 512<<10 {
		t.Fatalf("initial limits: %+v", l)
	}
	defaults := l.Entries()
	if defaults["task_concurrency"] != 500 {
		t.Fatalf("default task concurrency = %d, want 500", l.TaskConcurrency)
	}
	if l.ChannelDefaults().UpstreamHeaderTimeout != 10*time.Minute || l.ModelDefaults().UpstreamIdleTimeout != 10*time.Minute {
		t.Fatalf("upstream timeouts: %+v", l)
	}
	for _, key := range []string{"zip_bytes", "tree_bytes", "tree_entries"} {
		if defaults[key] != 0 {
			t.Fatal("archive default", key)
		}
		for _, n := range []int64{1, 0} {
			if err := v.Overrides.Apply(map[string]int64{key: n}); err != nil || v.Limits().Entries()[key] != n {
				t.Fatal(key, n, err)
			}
		}
	}
	if len(defaults) != reflect.TypeOf(l).NumField()-3 {
		t.Fatal("missing a default")
	}
	if model := l.ModelDefaults(); len(model.Entries()) != reflect.TypeOf(model).NumField() {
		t.Fatal("missing a model default")
	}
	for key, base := range defaults {
		step := int64(1)
		if maxMilliseconds(key) > 0 {
			step = int64(time.Millisecond)
		}
		for _, n := range []int64{base - step, base, base + step} {
			if err := v.Overrides.Apply(map[string]int64{key: n}); err != nil || v.Limits().Entries()[key] != n {
				t.Fatalf("%s = %d: %v", key, n, err)
			}
		}
		var reset int64
		if strings.HasSuffix(key, "_tokens") {
			reset = -1
		}
		if err := v.Overrides.Apply(map[string]int64{key: reset}); err != nil || len(v.Overrides.Entries()) != 0 || !maps.Equal(v.Limits().Entries(), defaults) {
			t.Fatalf("reset %s: %v", key, err)
		}
	}
	for _, invalid := range []map[string]int64{{"message_bytes": 1, "pdf_bytes": -1}, {"text_bytes": 1, "pdf_byte": 10}, {"temporary_ttl": 999999}, {"tick_retention": 1}} {
		if err := v.Overrides.Apply(invalid); !errors.Is(err, ErrInvalid) || v.Overrides != (Limits{}) {
			t.Fatalf("partial update %+v: %v", v.Overrides, err)
		}
	}
	v.Storage.MaxFileBytes = 32 << 20
	v.Overrides = Limits{PDFBytes: 64 << 20, ImageBytes: 16 << 20, ToolTimeout: 41 * time.Minute}
	if err := v.Overrides.Apply(nil); err != nil {
		t.Fatal(err)
	}
	l = v.Limits()
	if l.PDFBytes != 64<<20 || l.TextBytes != 32<<20 || l.ImageBytes != 16<<20 || l.ToolDefaults().MCPTimeout != 41*time.Minute {
		t.Fatalf("inheritance: %+v", l)
	}
	if err := v.Overrides.Apply(map[string]int64{"pdf_bytes": 0, "tool_timeout": 0}); err != nil || v.Limits().PDFBytes != 32<<20 || v.Limits().ToolDefaults().OCRTimeout != 10*time.Minute {
		t.Fatalf("clear: %v, %+v", err, v.Limits())
	}
	client := v.Limits().ClientValues()
	if client["pdf_bytes"] != 32<<20 || client["temporary_ttl"] != (24*time.Hour).Milliseconds() || client["command_timeout"] != 0 {
		t.Fatalf("client limits: %v", client)
	}
}

func TestUpstreamTimeoutOverrides(t *testing.T) {
	system := DefaultLimits()
	provider := ChannelLimits{UpstreamHeaderTimeout: 5 * time.Minute, UpstreamIdleTimeout: time.Minute}
	for _, tc := range []struct{ wait, idle, wantWait, wantIdle time.Duration }{{0, 0, 5, 1}, {10, 0, 10, 10}, {10, 2, 10, 2}, {0, 2, 5, 2}} {
		model := ModelLimits{UpstreamHeaderTimeout: tc.wait * time.Minute, UpstreamIdleTimeout: tc.idle * time.Minute}
		got := provider.Resolve(system, model)
		if got.UpstreamHeaderTimeout != tc.wantWait*time.Minute || got.UpstreamIdleTimeout != tc.wantIdle*time.Minute {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
	var old Limits
	if err := json.Unmarshal([]byte(`{"ocr_timeout":42,"upstream_header_timeout":43,"command_timeout":44,"tool_timeout":45}`), &old); err != nil || old != (Limits{ToolTimeout: 45}) {
		t.Fatal(old, err)
	}
	if got := (ToolLimits{OCRTimeout: 55}).Effective(old); got.OCRTimeout != 55 || got.WebTimeout != 45 {
		t.Fatal(got)
	}
}

func TestCompactionOverrides(t *testing.T) {
	v := Defaults()
	var model ModelLimits
	if got := v.Limits().Compaction(model); got != prompt.DefaultCompactionPolicy() {
		t.Fatalf("defaults: %+v", got)
	}
	if err := v.Overrides.Apply(map[string]int64{"reserve_tokens": 2000, "background_tokens": 0, "keep_recent_tokens": 1000}); err != nil {
		t.Fatal(err)
	}
	got := v.Limits().ModelDefaults().Entries()
	if background, ok := got["background_tokens"]; !ok || background != 0 || got["reserve_tokens"] != 2000 || got["keep_recent_tokens"] != 1000 {
		t.Fatal(got)
	}
	if err := model.Apply(map[string]int64{"background_tokens": 5000, "keep_recent_tokens": 0}); err != nil {
		t.Fatal(err)
	}
	want := prompt.CompactionPolicy{ReserveTokens: 2000, BackgroundTokens: 5000, KeepRecentTokens: 0}
	if got := v.Limits().Compaction(model); got != want {
		t.Fatalf("model overrides: %+v", got)
	}
	before := v.Overrides
	if err := v.Overrides.Apply(map[string]int64{"reserve_tokens": 0, "background_tokens": -2}); !errors.Is(err, ErrInvalid) || v.Overrides != before {
		t.Fatalf("invalid patch should be atomic: %+v, %v", v.Overrides, err)
	}
	if err := model.Apply(map[string]int64{"reserve_tokens": 0, "background_tokens": -1}); err != nil {
		t.Fatal(err)
	}
	if got := v.Limits().Compaction(model); got != (prompt.CompactionPolicy{}) {
		t.Fatalf("explicit zeroes: %+v", got)
	}
	data, err := json.Marshal(model)
	if err != nil || string(data) != `{"reserve_tokens":0,"keep_recent_tokens":0}` {
		t.Fatalf("stored overrides: %s, %v", data, err)
	}
	var restored ModelLimits
	if err := json.Unmarshal(data, &restored); err != nil || restored != model {
		t.Fatalf("restore overrides: %+v, %v", restored, err)
	}
	if err := json.Unmarshal([]byte(`{"background_tokens":-1}`), &restored); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted a negative count in storage: %v", err)
	}
}

func TestWebTimerRange(t *testing.T) {
	var limits Limits
	keys := DefaultLimits().WebTimeouts()
	keys["passkey_timeout"] = 0
	for key := range keys {
		maxTimeout := math.MaxInt32 * time.Millisecond
		if key == "passkey_timeout" {
			maxTimeout = math.MaxUint32 * time.Millisecond
		}
		for _, duration := range []time.Duration{time.Nanosecond, time.Millisecond, maxTimeout, maxTimeout + time.Millisecond} {
			err := limits.Apply(map[string]int64{key: int64(duration)})
			// Uploads recheck longer delays and round fractional milliseconds up.
			if (key == "upload_idle_timeout" || duration == time.Millisecond || duration == maxTimeout) != (err == nil) {
				t.Fatalf("%s = %s: %v", key, duration, err)
			}
		}
	}
	// Web search runs on the server and does not use a browser timer.
	var channel ToolLimits
	if err := channel.Apply(map[string]int64{"web_timeout": math.MaxInt64}); err != nil || channel.WebTimeout != math.MaxInt64 {
		t.Fatalf("search timeout %s: %v", channel.WebTimeout, err)
	}
}

func TestSQLiteBusyTimeoutSettings(t *testing.T) {
	const maxTimeout = math.MaxInt32 * time.Millisecond
	var limits Limits
	for _, invalid := range []time.Duration{-time.Millisecond, time.Nanosecond, time.Second + 1, maxTimeout + time.Millisecond} {
		changes := map[string]int64{"sqlite_busy_timeout": int64(invalid), "message_bytes": 42}
		if err := limits.Apply(changes); !errors.Is(err, ErrInvalid) || limits != (Limits{}) {
			t.Fatalf("accepted timeout %s or partially applied changes: %+v, %v", invalid, limits, err)
		}
	}
	ctx := t.Context()
	db := openDatabase(t, store.Config{DataRoot: t.TempDir()})
	initial := Defaults()
	initial.Overrides.SQLiteBusyTimeout = 1234 * time.Millisecond
	settings, err := OpenWithDefaults(ctx, db, initial)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want time.Duration) {
		t.Helper()
		ms, err := db.RuntimeSetting.Query().Modify(func(q *sql.Selector) {
			q.SelectExpr(sql.Raw("(SELECT timeout FROM pragma_busy_timeout)"))
		}).Int(ctx)
		if err != nil || int64(ms) != want.Milliseconds() || settings.Limits().SQLiteBusyTimeout != want {
			t.Fatalf("busy_timeout = %d, %v, want %d", ms, err, want.Milliseconds())
		}
	}
	check(initial.Overrides.SQLiteBusyTimeout)
	for _, timeout := range []time.Duration{time.Millisecond, maxTimeout, 0} {
		before := settings.Current()
		_, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, before.Revision, func(v *Values) error {
			return v.Overrides.Apply(map[string]int64{"sqlite_busy_timeout": int64(timeout)})
		})
		if err != nil {
			t.Fatal(err)
		}
		settings.PublishCommitted(before)
		if timeout == 0 {
			check(store.DefaultSQLiteBusyTimeout)
		} else {
			check(timeout)
		}
	}
}

func TestToolChannelDeadlineInheritance(t *testing.T) {
	system := DefaultLimits()
	system.HTTPTimeout = 30 * time.Second
	for _, tc := range []struct{ kind, key string }{
		{"document", "ocr_timeout"}, {"asr", "asr_timeout"}, {"speech", "speech_timeout"},
		{"image", "image_timeout"}, {"mcp", "mcp_timeout"}, {"search", "web_timeout"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var channel ToolLimits
			for _, row := range []struct{ global, override, want int }{{10, 0, 10}, {10, 2, 2}, {10, 20, 20}, {10, 0, 10}, {10, 45, 45}, {60, 45, 45}, {60, 0, 60}} {
				system.ToolTimeout = time.Duration(row.global) * time.Minute
				if err := channel.Apply(map[string]int64{tc.key: int64(row.override) * int64(time.Minute)}); err != nil {
					t.Fatal(err)
				}
				effective := channel.Effective(system).ForKind(tc.kind)
				if got := time.Duration(effective.Entries()[tc.key]); got != time.Duration(row.want)*time.Minute {
					t.Fatalf("%+v got %s", row, got)
				}
			}
			if len(channel.Entries()) > 0 {
				t.Fatal("cleared override still stored", channel)
			}
		})
	}
}
