package terminal

import (
	"bytes"
	"strings"
	"testing"
)

func TestFrameSkipsUnchangedTerminalOutput(t *testing.T) {
	var output bytes.Buffer
	p := painter{output: &output, width: 24, height: 8}
	view := layout{rows: []string{"composer", "", ""}, cursor: &cursorPosition{column: 2}}
	frame := func() string {
		t.Helper()
		output.Reset()
		if err := p.frame(view); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}

	if got := frame(); !strings.Contains(got, "composer") || !strings.Contains(got, "\x1b[3G") {
		t.Fatalf("first frame = %q", got)
	}
	view.rows = view.rows[:2]
	if got := frame(); got != "" {
		t.Fatalf("equivalent frame wrote %q", got)
	}
	view.cursor.column = 4
	if got := frame(); !strings.Contains(got, "\x1b[5G") {
		t.Fatalf("cursor change wrote %q", got)
	}
	view.cursor = nil
	if got := frame(); !strings.Contains(got, "\x1b[?25l") {
		t.Fatalf("cursor hiding wrote %q", got)
	}
	if got := frame(); got != "" {
		t.Fatalf("unchanged hidden cursor frame wrote %q", got)
	}
	view.rows[0] = "new composer"
	if got := frame(); !strings.Contains(got, "new composer") {
		t.Fatalf("changed rows wrote %q", got)
	}
	p.width++
	if got := frame(); !strings.Contains(got, "new composer") {
		t.Fatalf("resized frame wrote %q", got)
	}
}

func TestFrameFlushesPendingTerminalOutput(t *testing.T) {
	var output bytes.Buffer
	p := painter{output: &output, width: 24, height: 8}
	view := layout{rows: []string{"composer"}, cursor: &cursorPosition{column: 2}}
	if err := p.frame(view); err != nil {
		t.Fatal(err)
	}
	for _, pending := range []struct {
		queue func()
		want  string
	}{
		{func() { p.buf.WriteString("\x1b[?2004h") }, "\x1b[?2004h"},
		{func() { p.message("user", "history") }, "history"},
		{p.rebuild, "\x1b[3J"},
	} {
		output.Reset()
		pending.queue()
		if err := p.frame(view); err != nil {
			t.Fatal(err)
		}
		got := output.String()
		if index := strings.Index(got, pending.want); index < 0 || strings.Index(got, "composer") <= index {
			t.Fatalf("expected %q before composer in %q", pending.want, got)
		}
	}
	output.Reset()
	if err := p.frame(view); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("flushed frame wrote again: %q", output.String())
	}
}
