package codemode

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MoeForge/moejs"
)

type output struct {
	text, logs []string
	images     []Image
	afterText  []int
}

var sourceLocation = regexp.MustCompile(`codemode\.js:([0-9]+):`)
var hiddenGlobal = regexp.MustCompile(`^ReferenceError: Cannot access '(api|tools|ALL_TOOLS|describeTool|describeNamespace|searchTools|text|image|console|exit|store|load|performance)' before initialization$`)

// CompileFunction wraps the source in two lines before the function body.
func scriptStack(stack string) string {
	lines := strings.Split(stack, "\n")
	frames := lines[:0]
	for i, line := range lines {
		if i > 0 && strings.Contains(line, "(globals.js:") {
			continue
		}
		if i == 0 {
			if m := hiddenGlobal.FindStringSubmatch(line); m != nil {
				line += ". The local variable hides the global " + m[1] + ". Rename the variable."
			}
		}
		if i > 0 || strings.HasPrefix(line, "codemode.js:") {
			line = sourceLocation.ReplaceAllStringFunc(line, func(location string) string {
				number, _ := strconv.Atoi(location[len("codemode.js:") : len(location)-1])
				return "codemode.js:" + strconv.Itoa(max(1, number-2)) + ":"
			})
		}
		frames = append(frames, line)
	}
	return strings.Join(frames, "\n")
}

func (o *output) emit(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	s := moejs.Arg(args, 1).String()
	switch moejs.Arg(args, 0).String() {
	case "text":
		o.text = append(o.text, s)
	case "console":
		o.logs = append(o.logs, s)
	case "image", "imageReference":
		img := Image{Reference: s}
		if moejs.Arg(args, 0).String() == "image" {
			var err error
			img, err = parseImage(s)
			if err != nil {
				return moejs.Undefined(), err
			}
			img.Note = moejs.Arg(args, 2).String()
		}
		for _, seen := range o.images {
			if seen.Reference == img.Reference && seen.Data == img.Data {
				return moejs.Undefined(), nil
			}
		}
		o.images = append(o.images, img)
		o.afterText = append(o.afterText, len(o.text))
	}
	return moejs.Undefined(), nil
}

func parseImage(uri string) (Image, error) {
	header, data, ok := strings.Cut(uri, ",")
	header = strings.ToLower(header)
	if !ok || !strings.HasPrefix(header, "data:") || !slices.Contains(strings.Split(header, ";")[1:], "base64") {
		return Image{}, errors.New("image() expects an image block or a base64 data URL")
	}
	data = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, data)
	body, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return Image{}, fmt.Errorf("invalid image data: %w", err)
	}
	mime := http.DetectContentType(body)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return Image{Data: data, MimeType: mime}, nil
	default:
		return Image{}, errors.New("image() expects PNG, JPEG, GIF or WebP")
	}
}

func (o *output) result(maxTokens *int, calls []Call, err error) Result {
	r := Result{MaxOutputTokens: maxTokens, Images: o.images, Calls: calls}
	var b strings.Builder
	for i := 0; i <= len(o.text); i++ {
		// Formatting depends on the final number of text() calls.
		for j := len(r.ImageOffsets); j < len(o.images) && o.afterText[j] == i; j++ {
			r.ImageOffsets = append(r.ImageOffsets, b.Len())
		}
		if i == len(o.text) {
			break
		}
		if i > 0 && !strings.HasSuffix(o.text[i-1], "\n") {
			b.WriteByte('\n')
		}
		if len(o.text) > 1 {
			fmt.Fprintf(&b, "==> text %d/%d <==\n", i+1, len(o.text))
		}
		b.WriteString(o.text[i])
	}
	if len(o.logs) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("<console_output>\n")
		b.WriteString(strings.Join(o.logs, "\n"))
		b.WriteString("\n</console_output>")
	}
	if err != nil {
		r.Error = err.Error()
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "Script error: %s", err)
		if len(calls) > 0 {
			b.WriteString("\nTool calls (effects are not undone):")
			for _, c := range calls {
				fmt.Fprintf(&b, " %s (%s)", c.Name, c.Status)
			}
		}
	}
	r.Text = b.String()
	r.Preview = r.Text
	if maxTokens != nil {
		n := utf8.RuneCountInString(r.Text)
		if *maxTokens < (n+3)/4 {
			half := *maxTokens * 2
			runes := []rune(r.Text)
			head, tail := string(runes[:half]), string(runes[n-half:])
			r.Preview = fmt.Sprintf("%s…[%d characters omitted]…%s", head, n-2*half, tail)
			for _, offset := range r.ImageOffsets {
				if offset > len(head) {
					offset = len(r.Preview) - min(len(tail), len(r.Text)-offset)
				}
				r.PreviewImageOffsets = append(r.PreviewImageOffsets, offset)
			}
		}
	}
	return r
}
