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

// BashDetails is host-only metadata. A non-zero exit can have complete output.
type BashDetails struct {
	Ref         string `json:"ref,omitempty"`
	Bytes       int64  `json:"bytes"`
	ExitCode    int    `json:"exit_code"`
	Incomplete  bool   `json:"incomplete,omitempty"`
	TimedOut    bool   `json:"timed_out,omitempty"`
	Cancelled   bool   `json:"cancelled,omitempty"`
	SaveError   string `json:"save_error,omitempty"`
	StreamError string `json:"stream_error,omitempty"`
}

func BashOutputDetails(metadata string) *BashDetails {
	var value struct {
		Output *BashDetails `json:"bash_output"`
	}
	if json.Unmarshal([]byte(metadata), &value) != nil {
		return nil
	}
	return value.Output
}

func (d *BashDetails) Attach(ctx context.Context, result Result, output string) Result {
	d.Bytes = int64(len(output))
	if store := core.ToolLimitsFrom(ctx).Store; store != nil {
		ref, err := store.Put(context.WithoutCancel(ctx), output)
		if err != nil {
			d.SaveError = err.Error()
		} else {
			d.Ref = ref
		}
	}
	return model.WithResponseMetadata(result, map[string]any{"bash_output": d})
}

// BashStream reports the same plain text as bash results. Retain incomplete
// UTF-8 and terminal escapes across writes, including desktop frame boundaries.
type BashStream struct {
	ctx     context.Context
	mu      sync.Mutex
	offset  int64
	pending strings.Builder
	timer   *time.Timer
	filter  shellFilter
	err     error
}

func NewBashStream(ctx context.Context) *BashStream {
	return &BashStream{ctx: ctx}
}

func (s *BashStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending.WriteString(s.filter.clean(string(p), false))
	if s.timer == nil && s.pending.Len() > 0 {
		// Coalesce small writes from shell builtins without delaying completion.
		s.timer = time.AfterFunc(40*time.Millisecond, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.flush()
		})
	}
	return len(p), nil
}

func (s *BashStream) flush() {
	s.timer = nil
	if s.pending.Len() == 0 {
		return
	}
	chunk := s.pending.String()
	s.pending.Reset()
	if s.err == nil {
		s.err = core.EmitToolOutput(s.ctx, s.offset, chunk)
	}
	s.offset += int64(len(chunk))
}

func (s *BashStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.pending.WriteString(s.filter.clean("", true))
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
	return filter.clean(r.Output, true)
}

func (f *shellFilter) clean(text string, final bool) string {
	text = f.partial + text
	f.partial = ""
	var out strings.Builder
	for len(text) > 0 {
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
	return out.String()
}
