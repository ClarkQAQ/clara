package terminal

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/pkg/util/utf8util"
	"github.com/charmbracelet/x/ansi"
	"github.com/hinshun/vt10x"
)

type terminalScreen struct {
	vt10x.Terminal
	parsed int
}

func (w *terminalWindow) render() terminalScreen {
	s := &w.screen
	if s.Terminal == nil {
		s.Terminal = vt10x.New(vt10x.WithSize(w.Cols, w.Rows))
	}
	if c, r := s.Size(); c != w.Cols || r != w.Rows {
		s.Resize(w.Cols, w.Rows)
	}
	n, _ := s.Write(w.History[s.parsed:])
	s.parsed += n
	return *s
}

func (w *terminalWindow) applicationCursor() bool {
	return w.render().Mode()&vt10x.ModeAppCursor != 0
}

// Reduce each terminal line to the text left after progress updates and edits.
// The final prompt keeps its trailing spaces, unlike completed lines.
func terminalPlain(data []byte) string {
	var out strings.Builder
	var line []rune
	col := 0
	for len(data) > 0 {
		r, n := utf8.DecodeRune(data)
		if r == ansi.ESC || (r >= 0x80 && r <= 0x9f) {
			if n == 2 {
				data = data[1:]
			}
			seq, _, count, _ := ansi.DecodeSequence(data, 0, nil)
			switch string(seq) {
			case "\x1b[K", "\x1b[0K", "\x9bK", "\x9b0K":
				line = line[:col]
			case "\x1b[2K", "\x9b2K":
				line = line[:col]
				fallthrough
			case "\x1b[1K", "\x9b1K":
				for i := range col {
					line[i] = ' '
				}
			}
			data = data[max(count, 1):]
			continue
		}
		data = data[n:]
		switch r {
		case '\n':
			out.WriteString(strings.TrimRightFunc(string(line), unicode.IsSpace))
			out.WriteByte('\n')
			col, line = 0, line[:0]
		case '\r':
			col = 0
		case '\b':
			col = max(0, col-1)
		default:
			if r != '\t' && unicode.IsControl(r) {
				continue
			}
			if col == len(line) {
				line = append(line, r)
			} else {
				line[col] = r
			}
			col++
		}
	}
	out.WriteString(string(line))
	return out.String()
}

func (w *terminalWindow) answer(actor string, a terminalAction, start int64, waited string) terminalAnswer {
	end := w.Size
	if w.Running {
		end = int64(utf8util.CompleteEnd(w.History))
	}
	start = min(start, end)
	out := terminalAnswer{terminalSummary: w.terminalSummary, Waited: waited, Offset: start, NextOffset: end}
	if actor != "" {
		out.Control = "available"
		if w.Driver == actor {
			out.Control = "driving"
		} else if w.Driver != "" {
			out.Control = "following"
		}
	}
	if a.Op == "capture" {
		out.Waited = ""
	}
	if a.Op == "rename" {
		out.NextOffset = start
		out.Unread = start < w.Size
		return out
	}
	if a.Op == "resize" {
		return out
	}
	if actor != "" && a.Op != "capture" {
		out.Output = string(w.History[start:end])
		return out
	}
	screen := w.render()
	if a.Op == "capture" || w.Running && a.Offset == nil && screen.Mode()&vt10x.ModeAltScreen != 0 {
		lines := strings.Split(strings.TrimSuffix(screen.String(), "\n"), "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " ")
		}
		if a.Scrollback > 0 && screen.Mode()&vt10x.ModeAltScreen == 0 {
			raw := strings.Split(terminalPlain(w.History), "\n")
			previous := max(0, len(raw)-w.Rows)
			lines = append(raw[max(0, previous-a.Scrollback):previous:previous], lines...)
		}
		out.Screen = true
		out.Output = strings.TrimRight(strings.Join(lines, "\n"), "\n")
		return out
	}
	out.Output = terminalPlain(w.History[start:end])
	// Match Roam's preview in characters. An explicit byte offset always
	// retrieves the original range, independent of the shared read cursor.
	const preview = 16 * 1024
	if a.Offset == nil && utf8.RuneCountInString(out.Output) > preview {
		runes := []rune(out.Output)
		out.Skipped = len(runes) - preview
		out.Output = string(runes[out.Skipped:])
	}
	return out
}

var keySequences = map[string]string{
	"Enter": "\r", "Tab": "\t", "BTab": "\x1b[Z", "Escape": "\x1b", "BSpace": "\x7f", "Space": " ",
	"Up": "\x1b[A", "Down": "\x1b[B", "Right": "\x1b[C", "Left": "\x1b[D", "Home": "\x1b[H", "End": "\x1b[F",
	"PageUp": "\x1b[5~", "PgUp": "\x1b[5~", "PPage": "\x1b[5~", "PageDown": "\x1b[6~", "PgDn": "\x1b[6~", "NPage": "\x1b[6~",
	"IC": "\x1b[2~", "Insert": "\x1b[2~", "DC": "\x1b[3~", "Delete": "\x1b[3~",
	"F1": "\x1bOP", "F2": "\x1bOQ", "F3": "\x1bOR", "F4": "\x1bOS", "F5": "\x1b[15~", "F6": "\x1b[17~", "F7": "\x1b[18~", "F8": "\x1b[19~",
	"F9": "\x1b[20~", "F10": "\x1b[21~", "F11": "\x1b[23~", "F12": "\x1b[24~",
}

func terminalKeys(text string, keys []string, appCursor bool) (string, []int) {
	var b strings.Builder
	b.WriteString(text)
	var pauses []int
	for i, key := range keys {
		seq := terminalKey(key, appCursor)
		b.WriteString(seq)
		if seq == "\x1b" && i < len(keys)-1 {
			pauses = append(pauses, b.Len())
		}
	}
	return b.String(), pauses
}

func terminalKey(key string, appCursor bool) string {
	name := key
	ctrl, alt, shift := false, false, false
	for len(name) > 2 && name[1] == '-' && strings.ContainsRune("CMS", rune(name[0])) {
		switch name[0] {
		case 'C':
			ctrl = true
		case 'M':
			alt = true
		case 'S':
			shift = true
		}
		name = name[2:]
	}
	if len(name) == 2 && name[0] == '^' {
		ctrl = true
		name = name[1:]
	}
	seq, named := keySequences[name]
	if !named {
		if utf8.RuneCountInString(name) != 1 {
			return key
		}
		seq = name
		if shift {
			seq = strings.ToUpper(seq)
		}
	}
	if named && strings.HasPrefix(seq, "\x1b") && len(seq) >= 3 {
		mod := 1
		if shift {
			mod++
		}
		if alt {
			mod += 2
		}
		if ctrl {
			mod += 4
		}
		if mod != 1 {
			code := "1"
			if seq[len(seq)-1] == '~' {
				code = seq[2 : len(seq)-1]
			}
			return "\x1b[" + code + ";" + strconv.Itoa(mod) + seq[len(seq)-1:]
		}
		if appCursor && strings.ContainsRune("ABCDHF", rune(seq[2])) {
			return "\x1bO" + seq[2:]
		}
	}
	if shift && name == "Tab" {
		seq = keySequences["BTab"]
	}
	if ctrl && len(seq) == 1 {
		switch seq {
		case "?", "8":
			seq = "\x7f"
		case "/", "7":
			seq = "\x1f"
		case "2":
			seq = "\x00"
		case "3", "4", "5", "6":
			seq = string(seq[0] - '3' + 27)
		case "\x7f":
			seq = "\b"
		default:
			seq = string(seq[0] & 31)
		}
	}
	if alt {
		return "\x1b" + seq
	}
	return seq
}
