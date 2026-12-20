package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"unicode/utf8"

	"clara/web"
	"github.com/dop251/goja"
)

const maxSteps = 100

var editorProgram = sync.OnceValues(func() (*goja.Program, error) {
	source, err := fs.ReadFile(web.Assets(), "wiki-codec.js")
	if err != nil {
		return nil, fmt.Errorf("read wiki editor asset: %w", err)
	}
	return goja.Compile("wiki-codec.js", string(source), true)
})

var editorRuntimes sync.Pool

func editorCall(ctx context.Context, method string, args ...string) ([]byte, error) {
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
	stop := context.AfterFunc(ctx, func() {
		runtime.Interrupt(ctx.Err())
		close(done)
	})
	defer func() {
		if !stop() {
			<-done
			runtime.ClearInterrupt()
		}
		editorRuntimes.Put(runtime)
	}()
	result, err := call(goja.Undefined(), values...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fs.ErrInvalid
	}
	return []byte(result.String()), nil
}

func validWikiJSON(data []byte) bool {
	return len(data) != 0 && utf8.Valid(data) && json.Valid(data)
}

func validWikiMarkdown(markdown string) bool {
	return utf8.ValidString(markdown)
}

func ParseEditorMarkdown(ctx context.Context, markdown string) (json.RawMessage, error) {
	if !validWikiMarkdown(markdown) {
		return nil, fs.ErrInvalid
	}
	data, err := editorCall(ctx, "parseWiki", markdown)
	if err == nil && !validWikiJSON(data) {
		err = fs.ErrInvalid
	}
	return data, err
}

func ApplyEditorSteps(ctx context.Context, document json.RawMessage, steps []json.RawMessage) (json.RawMessage, string, error) {
	return applyEditorSteps(ctx, document, steps, nil)
}

func applyEditorSteps(ctx context.Context, document json.RawMessage, steps []json.RawMessage, source *string) (json.RawMessage, string, error) {
	if !validWikiJSON(document) || len(steps) == 0 {
		return nil, "", fs.ErrInvalid
	}
	for len(steps) > maxSteps {
		// Only the final batch needs to serialize Markdown.
		next, _, err := applyEditorBatch(ctx, document, steps[:maxSteps], "document")
		if err != nil {
			return nil, "", err
		}
		document, steps = next, steps[maxSteps:]
	}
	if source == nil {
		return applyEditorBatch(ctx, document, steps, "markdown")
	}
	next, _, err := applyEditorBatch(ctx, document, steps, "document")
	return next, *source, err
}

func applyEditorBatch(ctx context.Context, document json.RawMessage, steps []json.RawMessage, output string) (json.RawMessage, string, error) {
	changes, err := json.Marshal(steps)
	if err != nil {
		return nil, "", fs.ErrInvalid
	}
	data, err := editorCall(ctx, "applyWiki", string(document), string(changes), output)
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
	if !validWikiJSON(result.Document) || !validWikiMarkdown(result.Markdown) {
		return nil, "", fs.ErrInvalid
	}
	return result.Document, result.Markdown, nil
}

func ReplaceEditorMarkdown(ctx context.Context, document json.RawMessage, markdown string) ([]json.RawMessage, error) {
	if !validWikiJSON(document) || !validWikiMarkdown(markdown) {
		return nil, fs.ErrInvalid
	}
	data, err := editorCall(ctx, "replaceWiki", string(document), markdown)
	if err != nil {
		return nil, err
	}
	var steps []json.RawMessage
	if err := json.Unmarshal(data, &steps); err != nil {
		return nil, fmt.Errorf("decode wiki replacement: %w", err)
	}
	return steps, nil
}
