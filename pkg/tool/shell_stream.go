package tool

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
)

// ShellDetails is host-only metadata. A non-zero exit can have complete output.
type ShellDetails struct {
	Ref         string `json:"ref,omitempty"`
	Bytes       int64  `json:"bytes"`
	ExitCode    int    `json:"exit_code"`
	Incomplete  bool   `json:"incomplete,omitempty"`
	TimedOut    bool   `json:"timed_out,omitempty"`
	Cancelled   bool   `json:"cancelled,omitempty"`
	SaveError   string `json:"save_error,omitempty"`
	StreamError string `json:"stream_error,omitempty"`
}

func ShellOutputDetails(metadata string) *ShellDetails {
	var value struct {
		Output *ShellDetails `json:"shell_output"`
		Legacy *ShellDetails `json:"bash_output"`
	}
	if json.Unmarshal([]byte(metadata), &value) != nil {
		return nil
	}
	if value.Output == nil {
		return value.Legacy
	}
	return value.Output
}

func (d *ShellDetails) Attach(ctx context.Context, result Result, output string) Result {
	d.Bytes = int64(len(output))
	if store := core.ToolLimitsFrom(ctx).Store; store != nil {
		ref, err := store.Put(context.WithoutCancel(ctx), output)
		if err != nil {
			d.SaveError = err.Error()
		} else {
			d.Ref = ref
		}
	}
	return model.WithResponseMetadata(result, map[string]any{"shell_output": d})
}

// ShellStream reports the same plain text as shell results. Retain incomplete
// UTF-8 and terminal escapes across writes, including desktop frame boundaries.
type ShellStream struct {
	ctx    context.Context
	mu     sync.Mutex
	offset int64
	output strings.Builder
	retain bool
	timer  *time.Timer
	filter shellFilter
	err    error
}

func NewShellStream(ctx context.Context) *ShellStream {
	return &ShellStream{ctx: ctx}
}

func (s *ShellStream) Write(p []byte) (int, error) {
	return s.WriteString(string(p))
}

func (s *ShellStream) WriteString(text string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.output.Len()
	s.filter.appendTo(&s.output, text, false)
	if s.timer == nil && s.output.Len() > before {
		// Coalesce small writes from shell builtins without delaying completion.
		s.timer = time.AfterFunc(40*time.Millisecond, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.flush()
		})
	}
	return len(text), nil
}

func (s *ShellStream) flush() {
	s.timer = nil
	chunk := s.output.String()
	if s.retain {
		chunk = chunk[s.offset:]
	} else {
		s.output.Reset()
	}
	if s.err == nil && chunk != "" {
		s.err = core.EmitToolOutput(s.ctx, s.offset, chunk)
	}
	s.offset += int64(len(chunk))
}

func (s *ShellStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.filter.appendTo(&s.output, "", true)
	s.flush()
	return s.err
}

type shellFilter struct {
	partial string
	escape  byte
	started bool
}

func (r CommandResult) PlainOutput() string {
	var filter shellFilter
	var out strings.Builder
	filter.appendTo(&out, r.Output, true)
	return out.String()
}

func (f *shellFilter) appendTo(out *strings.Builder, text string, final bool) {
	text = f.partial + text
	f.partial = ""
	out.Grow(len(text))
	for len(text) > 0 {
		if f.escape == 0 {
			// Copy printable ASCII runs without decoding and re-encoding every rune.
			i := 0
			for i < len(text) && text[i] < utf8.RuneSelf && (text[i] >= ' ' || text[i] == '\n' || text[i] == '\t') {
				i++
			}
			if i != 0 {
				f.started = true
				out.WriteString(text[:i])
				text = text[i:]
				continue
			}
		}
		if !utf8.FullRuneInString(text) {
			if !final {
				f.partial = text
				break
			}
			text = string(utf8.RuneError)
		}
		r, n := utf8.DecodeRuneInString(text)
		text = text[n:]
		if !f.started {
			f.started = true
			if r == '\ufeff' {
				continue
			}
		}
		switch f.escape {
		case 0x1b:
			switch r {
			case '[':
				f.escape = '['
				continue
			case ']', 'P', 'X', '^', '_':
				f.escape = ']'
				continue
			}
			fallthrough
		case ' ':
			// Short escape sequences may include intermediate bytes (e.g. ESC ( B).
			if r >= ' ' && r <= '/' {
				f.escape = ' '
				continue
			}
			f.escape = 0
			if r >= '0' && r <= '~' {
				continue
			}
		case '[':
			if r >= ' ' && r <= '?' {
				continue
			}
			f.escape = 0
			if r >= '@' && r <= '~' {
				continue
			}
		case ']':
			switch r {
			case 7:
				f.escape = 0
			case 0x1b:
				f.escape = '\\'
			}
			continue
		case '\\':
			f.escape = ']'
			if r == '\\' || r == 7 {
				f.escape = 0
			}
			continue
		}
		if r == 0x1b {
			f.escape = 0x1b
			continue
		}
		if r < 32 && r != '\n' && r != '\t' || r >= 0xfff9 && r <= 0xfffb {
			continue
		}
		out.WriteRune(r)
	}
}
