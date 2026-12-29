package runtimesettings

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"clara/pkg/core/prompt"
)

func TestLimitSettings(t *testing.T) {
	v := Defaults()
	l := v.Limits()
	if l.PDFBytes != 128<<20 || l.TextBytes != 128<<20 || l.AnswerBytes != 32<<10 || l.MessageBytes != 512<<10 || l.ToolTimeout != 10*time.Minute || l.SSHCommandTimeout != 30*time.Minute || l.OutputBytes != 512<<10 {
		t.Fatalf("initial limits: %+v", l)
	}
	defaults := l.Entries()
	if defaults["task_concurrency"] != 500 {
		t.Fatalf("default task concurrency = %d, want 500", l.TaskConcurrency)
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
	for key, base := range defaults {
		for _, n := range []int64{base - 1, base, base + 1} {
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
	v.Overrides = Limits{PDFBytes: 64 << 20, ImageBytes: 16 << 20, CommandTimeout: 41 * time.Minute, SSHCommandTimeout: time.Hour}
	if err := v.Overrides.Apply(nil); err != nil {
		t.Fatal(err)
	}
	l = v.Limits()
	if l.PDFBytes != 64<<20 || l.TextBytes != 32<<20 || l.ImageBytes != 16<<20 || l.DesktopCommandTimeout != 41*time.Minute || l.SSHCommandTimeout != time.Hour {
		t.Fatalf("inheritance: %+v", l)
	}
	if err := v.Overrides.Apply(map[string]int64{"pdf_bytes": 0, "ssh_command_timeout": 0}); err != nil || v.Limits().PDFBytes != 32<<20 || v.Limits().SSHCommandTimeout != 41*time.Minute {
		t.Fatalf("clear: %v, %+v", err, v.Limits())
	}
	client := v.Limits().ClientValues()
	if client["pdf_bytes"] != 32<<20 || client["temporary_ttl"] != (24*time.Hour).Milliseconds() || client["command_timeout"] != 0 {
		t.Fatalf("client limits: %v", client)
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
	if got := v.Limits().ModelDefaults().Entries(); got["reserve_tokens"] != 2000 || got["keep_recent_tokens"] != 1000 || len(got) != 6 || got["background_tokens"] != 0 {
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
