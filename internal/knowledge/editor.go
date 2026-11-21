package knowledge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"
	"unicode/utf8"

	"clara-cloud/web"
	"github.com/dop251/goja"
)

const MaxMarkdownBytes = 256 << 10

const maxDocumentBytes = 768 << 10
const maxSteps = 100

var editorProgram = sync.OnceValues(func() (*goja.Program, error) {
	source, err := fs.ReadFile(web.Assets(), "wiki-codec.js")
	if err != nil {
		return nil, fmt.Errorf("read wiki editor asset: %w", err)
	}
	return goja.Compile("wiki-codec.js", string(source), true)
})

var editorRuntimes sync.Pool

func editorCall(method string, args ...string) ([]byte, error) {
	runtime, _ := editorRuntimes.Get().(*goja.Runtime)
	if runtime == nil {
		program, err := editorProgram()
		if err != nil {
			return nil, err
		}
		runtime = goja.New()
		if _, err := runtime.RunProgram(program); err != nil {
			return nil, fmt.Errorf("initialize wiki editor: %w", err)
		}
	}
	call, ok := goja.AssertFunction(runtime.Get(method))
	if !ok {
		return nil, fmt.Errorf("wiki editor method %s missing", method)
	}
	values := make([]goja.Value, 0, len(args))
	for _, arg := range args {
		values = append(values, runtime.ToValue(arg))
	}
	done := make(chan struct{})
	timer := time.AfterFunc(2*time.Second, func() {
		runtime.Interrupt("editing deadline")
		close(done)
	})
	defer func() {
		if !timer.Stop() {
			<-done
			runtime.ClearInterrupt()
		}
		editorRuntimes.Put(runtime)
	}()
	result, err := call(goja.Undefined(), values...)
	if err != nil {
		return nil, fs.ErrInvalid
	}
	return []byte(result.String()), nil
}

func validWikiJSON(data []byte, limit int) bool {
	return len(data) != 0 && len(data) <= limit && utf8.Valid(data) && json.Valid(data)
}

func validWikiMarkdown(markdown string) bool {
	return len(markdown) <= MaxMarkdownBytes && utf8.ValidString(markdown)
}

func ParseEditorMarkdown(markdown string) (json.RawMessage, error) {
	if !validWikiMarkdown(markdown) {
		return nil, fs.ErrInvalid
	}
	data, err := editorCall("parseWiki", markdown)
	if err == nil && !validWikiJSON(data, maxDocumentBytes) {
		err = fs.ErrInvalid
	}
	return data, err
}

func ApplyEditorSteps(document json.RawMessage, steps []json.RawMessage) (json.RawMessage, string, error) {
	return applyEditorSteps(document, steps, nil)
}

func applyEditorSteps(document json.RawMessage, steps []json.RawMessage, source *string) (json.RawMessage, string, error) {
	if !validWikiJSON(document, maxDocumentBytes) || len(steps) == 0 || len(steps) > maxSteps {
		return nil, "", fs.ErrInvalid
	}
	changes, err := json.Marshal(steps)
	if err != nil || len(changes) > maxDocumentBytes {
		return nil, "", fs.ErrInvalid
	}
	output := "markdown"
	if source != nil {
		output = "document"
	}
	data, err := editorCall("applyWiki", string(document), string(changes), output)
	if err != nil {
		return nil, "", err
	}
	var result struct {
		Document json.RawMessage
		Markdown string
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, "", errors.New("invalid wiki editor result")
	}
	if source != nil {
		result.Markdown = *source
	}
	if !validWikiJSON(result.Document, maxDocumentBytes) || !validWikiMarkdown(result.Markdown) {
		return nil, "", fs.ErrInvalid
	}
	return result.Document, result.Markdown, nil
}

func ReplaceEditorMarkdown(document json.RawMessage, markdown string) ([]json.RawMessage, error) {
	if !validWikiJSON(document, maxDocumentBytes) || !validWikiMarkdown(markdown) {
		return nil, fs.ErrInvalid
	}
	data, err := editorCall("replaceWiki", string(document), markdown)
	if err != nil {
		return nil, err
	}
	var steps []json.RawMessage
	if err := json.Unmarshal(data, &steps); err != nil {
		return nil, fmt.Errorf("decode wiki replacement: %w", err)
	}
	return steps, nil
}
