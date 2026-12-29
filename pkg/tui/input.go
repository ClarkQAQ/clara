package tui

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

type Key struct {
	Code string
	Text string
}

var pasteEnd = []byte("\x1b[201~")

func KeyboardMode() (enable, restore string) {
	if os.Getenv("TMUX") != "" {
		// tmux requests extended keys per pane through modifyOtherKeys.
		return "\x1b[>4;1m", "\x1b[>4m"
	}
	// Push Kitty's disambiguation flag and pop it on exit.
	return "\x1b[>1u", "\x1b[<1u"
}

// Decoder accepts arbitrarily split UTF-8 keys, escape sequences and bracketed pastes.
type Decoder struct {
	raw     *atomic.Bool
	buffer  []byte
	paste   []byte
	pasting bool
}

// Feed emits complete keys. Set timeout after an input pause to flush lone escapes.
func (d *Decoder) Feed(data []byte, timeout bool, emit func(Key)) {
	d.buffer = append(d.buffer, data...)
	if d.raw != nil && d.raw.Load() {
		// Forward control bytes and escape sequences unchanged to the attached PTY.
		end := len(d.buffer)
		detach := bytes.IndexByte(d.buffer, 0x1d)
		if detach >= 0 {
			end = detach
		} else if !timeout && end > 0 {
			start := end - 1
			for start > 0 && !utf8.RuneStart(d.buffer[start]) {
				start--
			}
			if !utf8.FullRune(d.buffer[start:]) {
				end = start
			}
		}
		if end > 0 {
			emit(Key{Code: "terminal", Text: string(d.buffer[:end])})
		}
		d.buffer = d.buffer[end:]
		if detach < 0 {
			return
		}
		d.raw.Store(false)
		emit(Key{Code: "detach"})
		d.buffer = d.buffer[1:]
	}
	for len(d.buffer) > 0 {
		if d.pasting {
			if end := bytes.Index(d.buffer, pasteEnd); end >= 0 {
				d.addPaste(d.buffer[:end])
				emit(Key{Code: "paste", Text: string(d.paste)})
				d.paste, d.pasting = nil, false
				d.buffer = d.buffer[end+len(pasteEnd):]
				continue
			}
			count := len(d.buffer) - len(pasteEnd) + 1
			if count > 0 {
				d.addPaste(d.buffer[:count])
				d.buffer = d.buffer[count:]
			}
			return
		}
		if d.buffer[0] != 0x1b {
			if !utf8.FullRune(d.buffer) && !timeout {
				return
			}
			r, size := utf8.DecodeRune(d.buffer)
			d.buffer = d.buffer[size:]
			switch r {
			case '\r':
				emit(Key{Code: "enter"})
			case '\n':
				emit(Key{Code: "newline"})
			case '\t':
				emit(Key{Code: "tab"})
			case 0x7f, 0x08:
				emit(Key{Code: "backspace"})
			case 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x0b, 0x0c, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a:
				emit(Key{Code: "ctrl-" + string('a'+r-1)})
			default:
				if r >= ' ' {
					emit(Key{Code: "text", Text: string(r)})
				}
			}
			continue
		}
		if len(d.buffer) == 1 && !timeout {
			return
		}
		if len(d.buffer) >= 2 {
			if d.buffer[1] >= 'a' && d.buffer[1] <= 'z' {
				emit(Key{Code: "alt-" + string(d.buffer[1])})
				d.buffer = d.buffer[2:]
				continue
			}
			switch d.buffer[1] {
			case '\r', '\n':
				emit(Key{Code: "newline"})
				d.buffer = d.buffer[2:]
				continue
			case '[', 'O':
				end := 2
				for end < len(d.buffer) && (d.buffer[end] < 0x40 || d.buffer[end] > 0x7e) {
					end++
				}
				if end == len(d.buffer) && !timeout && end < 64 {
					return
				}
				if end < len(d.buffer) && end < 64 {
					sequence := string(d.buffer[2 : end+1])
					d.buffer = d.buffer[end+1:]
					if sequence == "200~" {
						d.pasting = true
					} else if code := sequenceKey(sequence); code != "" {
						emit(Key{Code: code})
					}
					continue
				}
			}
		}
		d.buffer = d.buffer[1:]
		emit(Key{Code: "escape"})
	}
}

func (d *Decoder) addPaste(data []byte) {
	d.paste = append(d.paste, data...)
}

func sequenceKey(sequence string) string {
	switch sequence {
	case "A", "1A", "1;2A":
		return "up"
	case "B", "1B", "1;2B":
		return "down"
	case "C", "1C":
		return "right"
	case "D", "1D":
		return "left"
	case "H", "1H", "1~", "7~":
		return "home"
	case "F", "1F", "4~", "8~":
		return "end"
	case "3~":
		return "delete"
	case "5~":
		return "page-up"
	case "6~":
		return "page-down"
	case "Z", "1;2Z":
		return "backtab"
	}
	if strings.HasSuffix(sequence, "u") || strings.HasPrefix(sequence, "27;") && strings.HasSuffix(sequence, "~") {
		return extendedKey(sequence)
	}
	if strings.HasPrefix(sequence, "1;") {
		switch sequence[len(sequence)-1] {
		case 'C':
			return "word-right"
		case 'D':
			return "word-left"
		}
	}
	return ""
}

func extendedKey(sequence string) string {
	params := sequence[:len(sequence)-1]
	char, modifier, modified := strings.Cut(params, ";")
	if strings.HasSuffix(sequence, "~") {
		modifier, char, modified = strings.Cut(modifier, ";")
		if !modified {
			return ""
		}
	}
	mods := 0
	if modified {
		value, err := strconv.Atoi(modifier)
		if err != nil || value < 1 || value > 256 {
			return ""
		}
		mods = (value - 1) &^ (64 | 128) // Ignore Caps Lock and Num Lock.
	}
	if mods == 0 {
		switch char {
		case "57417":
			return "left"
		case "57418":
			return "right"
		case "57419":
			return "up"
		case "57420":
			return "down"
		case "57421":
			return "page-up"
		case "57422":
			return "page-down"
		case "57423":
			return "home"
		case "57424":
			return "end"
		case "57426":
			return "delete"
		}
	}
	switch char {
	case "13", "57414":
		switch mods {
		case 0:
			return "enter"
		case 1, 2, 3:
			return "newline"
		}
	case "27":
		if mods == 0 {
			return "escape"
		}
	case "9":
		switch mods {
		case 0:
			return "tab"
		case 1:
			return "backtab"
		}
	case "8", "127":
		if mods == 0 || mods == 4 {
			return "backspace"
		}
	}
	value, err := strconv.Atoi(char)
	if err != nil || value < 'a' || value > 'z' {
		return ""
	}
	switch mods {
	case 2:
		return "alt-" + string(rune(value))
	case 4:
		switch value {
		case 'h':
			return "backspace"
		case 'i':
			return "tab"
		case 'j':
			return "newline"
		case 'm':
			return "enter"
		default:
			return "ctrl-" + string(rune(value))
		}
	}
	return ""
}
