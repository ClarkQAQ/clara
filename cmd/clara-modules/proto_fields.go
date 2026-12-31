package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"text/scanner"
)

type protoField struct {
	Name   string
	Type   string
	Number int
}

var protoName = regexp.MustCompile("^[a-z][a-z0-9_]*$")
var protoType = regexp.MustCompile("^[.]?[A-Za-z_][A-Za-z0-9_]*([.][A-Za-z_][A-Za-z0-9_]*)*$")

type fieldSlot struct {
	path    string
	numbers map[int]string
	names   map[string]string
	lines   strings.Builder
}

func (f *fieldSlot) register(msg, name string, n int, src string) error {
	if prev := f.numbers[n]; prev != "" {
		return conflict(fmt.Sprintf("%s field %d", msg, n), prev, src)
	}
	if prev := f.names[name]; prev != "" {
		return conflict(msg+"."+name, prev, src)
	}
	f.numbers[n], f.names[name] = src, src
	return nil
}

const protoSlot = "// clara:fields"

// A marker belongs to the containing top-level message. Buf still checks
// reserved ranges, JSON names, types, imports and the final wire definition.
func (s *selection) extendMessages(files map[string]string, data map[string][]byte) error {
	slots := map[string]*fieldSlot{}
	type location struct {
		start, end int
		slot       *fieldSlot
	}
	positions := map[string][]location{}
	for _, key := range keys(data) {
		source := string(data[key])
		if !strings.Contains(source, protoSlot) {
			continue
		}
		var scan scanner.Scanner
		scan.Init(strings.NewReader(source))
		scan.Mode = scanner.ScanIdents | scanner.ScanStrings | scanner.ScanRawStrings | scanner.ScanInts | scanner.ScanComments | scanner.ScanChars
		path := files[key]
		var pkg, msg, prev, name string
		var slot *fieldSlot
		depth := 0
		for tok := scan.Scan(); tok != scanner.EOF; tok = scan.Scan() {
			word := scan.TokenText()
			if tok == scanner.Comment {
				if strings.TrimSpace(word) == protoSlot {
					if depth != 1 || slot == nil || pkg == "" {
						return fmt.Errorf("%s: %s must be inside a top-level message", path, protoSlot)
					}
					if old := slots[msg]; old != nil {
						return conflict(msg, old.path, path)
					}
					slots[msg] = slot
					start := scan.Position.Offset
					if i := strings.LastIndexByte(source[:start], '\n'); i >= 0 && strings.TrimSpace(source[i:start]) == "" {
						start = i + 1
					}
					end := scan.Position.Offset + len(word)
					if end < len(source) && source[end] == '\n' {
						end++
					}
					positions[key] = append(positions[key], location{start, end, slot})
				}
				continue
			}
			switch {
			case depth == 0 && word == "package":
				for t := scan.Scan(); t != scanner.EOF && t != ';'; t = scan.Scan() {
					pkg += scan.TokenText()
				}
			case depth == 0 && prev == "message":
				msg = pkg + "." + word
				slot = &fieldSlot{path: path, numbers: map[int]string{}, names: map[string]string{}}
			case word == "{":
				depth++
			case word == "}":
				depth--
				if depth == 0 {
					slot = nil
				}
			case depth == 1 && word == "=":
				name = prev
			case depth == 1 && prev == "=" && tok == scanner.Int && slot != nil:
				n, err := strconv.Atoi(word)
				if err == nil {
					slot.names[name], slot.numbers[n] = path, path
				}
			}
			prev = word
		}
	}
	for _, id := range keys(s.Active) {
		m := s.Active[id]
		for _, msg := range keys(m.ProtoFields) {
			slot := slots[msg]
			if slot == nil {
				return fmt.Errorf("%s: %s is missing or not open for fields", m.Dir, msg)
			}
			for _, field := range m.ProtoFields[msg] {
				if !protoName.MatchString(field.Name) || !protoType.MatchString(field.Type) || field.Number <= 0 || field.Number > 536870911 || field.Number >= 19000 && field.Number <= 19999 {
					return fmt.Errorf("%s: invalid field %s.%s = %d", m.Dir, msg, field.Name, field.Number)
				}
				if err := slot.register(msg, field.Name, field.Number, m.Dir+"/module.json"); err != nil {
					return err
				}
				fmt.Fprintf(&slot.lines, "  %s %s = %d;\n", field.Type, field.Name, field.Number)
			}
		}
	}
	for key, edits := range positions {
		var out strings.Builder
		last := 0
		for _, e := range edits {
			out.Write(data[key][last:e.start])
			out.WriteString(e.slot.lines.String())
			last = e.end
		}
		out.Write(data[key][last:])
		data[key] = []byte(out.String())
	}
	return nil
}
