package model

// jsonOutput tracks the path of the current string in a non-streaming
// response. A single text or audio field can span many reads. Don't wait for
// the end of that string (or treat metadata, framing or whitespace as output).
// Validation and decoding stay with the protocol decoder.
type jsonOutput struct {
	stack                                []outputPath
	key                                  []byte
	inString, escape, readingKey, output bool
}

type outputPath struct {
	field           string
	object, wantKey bool
}

func (j *jsonOutput) feed(p []byte) bool {
	progress := false
	for _, ch := range p {
		if j.inString {
			switch {
			case j.escape:
				j.escape = false
			case ch == '\\':
				j.escape = true
			case ch == '"':
				j.inString = false
				if j.readingKey {
					top := &j.stack[len(j.stack)-1]
					top.field = string(j.key)
					top.wantKey = false
					j.key = j.key[:0]
				}
				continue
			}
			if j.readingKey {
				j.key = append(j.key, ch)
			} else if j.output {
				progress = true
			}
			continue
		}
		n := len(j.stack)
		switch ch {
		case '{', '[':
			j.stack = append(j.stack, outputPath{object: ch == '{', wantKey: ch == '{'})
		case '}', ']':
			if n > 0 {
				j.stack = j.stack[:n-1]
			}
		case ',':
			if n > 0 {
				j.stack[n-1].wantKey = j.stack[n-1].object
			}
		case '"':
			j.inString = true
			j.readingKey = n > 0 && j.stack[n-1].wantKey
			j.output = !j.readingKey && j.isOutput()
		}
	}
	return progress
}

func (j *jsonOutput) isOutput() bool {
	s := j.stack
	if len(s) < 3 || s[0].field != "choices" && s[0].field != "output" {
		return false
	}
	last := len(s) - 1
	switch s[last].field {
	case "text", "content", "reasoning", "reasoning_content", "refusal", "arguments", "input", "transcript", "summary":
		return true
	case "data":
		return s[last-1].field == "audio" || s[last-2].field == "reasoning_details"
	}
	return false
}
