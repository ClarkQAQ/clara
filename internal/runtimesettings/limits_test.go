package runtimesettings

import (
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"
)

func TestLimitSettings(t *testing.T) {
	v := Defaults()
	l := v.Limits()
	if l.PDFBytes != 128<<20 || l.TextBytes != 128<<20 || l.AnswerBytes != 32<<10 || l.MessageBytes != 512<<10 || l.ToolTimeout != 10*time.Minute || l.LocalCommandTimeout != 30*time.Minute || l.OutputBytes != 512<<10 {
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
		if err := v.Overrides.Apply(map[string]int64{key: 0}); err != nil || len(v.Overrides.Entries()) != 0 || !maps.Equal(v.Limits().Entries(), defaults) {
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
	if l.PDFBytes != 64<<20 || l.TextBytes != 32<<20 || l.ImageBytes != 16<<20 || l.DesktopCommandTimeout != 41*time.Minute || l.LocalCommandTimeout != 41*time.Minute || l.SSHCommandTimeout != time.Hour {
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
