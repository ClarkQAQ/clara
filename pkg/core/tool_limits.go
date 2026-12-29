package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"clara/pkg/model"
)

// ErrWaitTimeout distinguishes a tool's own wait limit from cancellation of the parent.
var ErrWaitTimeout = errors.New("task wait expired")

const (
	DefaultWebQueryRunes  = 1024
	DefaultToolTimeout    = 10 * time.Minute
	DefaultPersistTimeout = 10 * time.Second
)

// OutputStore keeps immutable tool results in the host's conversation scope.
type OutputStore interface {
	Put(ctx context.Context, text string) (string, error)
	Get(ctx context.Context, ref string) (string, error)
}

type ToolLimits struct {
	Timeout, TaskWait, PersistTimeout time.Duration
	Parallel, OutputBytes             int
	WebQueryRunes, WebResults         int
	Store                             OutputStore
	batchBytes                        int
}

type toolLimitsKey struct{}

func WithToolLimits(ctx context.Context, limits ToolLimits) context.Context {
	return context.WithValue(ctx, toolLimitsKey{}, limits)
}

func ToolLimitsFrom(ctx context.Context) ToolLimits {
	limits, _ := ctx.Value(toolLimitsKey{}).(ToolLimits)
	if limits.Timeout <= 0 {
		limits.Timeout = DefaultToolTimeout
	}
	if limits.TaskWait <= 0 {
		limits.TaskWait = limits.Timeout
	}
	if limits.PersistTimeout <= 0 {
		limits.PersistTimeout = DefaultPersistTimeout
	}
	if limits.Parallel <= 0 {
		limits.Parallel = 5
	}
	if limits.OutputBytes <= 0 {
		limits.OutputBytes = 512 << 10
	}
	if limits.WebQueryRunes <= 0 {
		limits.WebQueryRunes = DefaultWebQueryRunes
	}
	if limits.WebResults <= 0 {
		limits.WebResults = 50
	}
	return limits
}

// Share the configured page budget. Allow an extra page for instructions
// and continuation notes before re-paging independent ranges.
func (l ToolLimits) forBatch(count int) ToolLimits {
	if count > 1 && l.Store != nil {
		l.OutputBytes = max(utf8.UTFMax, l.OutputBytes/count)
		l.batchBytes = 2 * l.OutputBytes
	}
	return l
}

// FitsBatch reports whether an independently paged result can stay inline.
func (l ToolLimits) FitsBatch(n int) bool {
	return l.batchBytes == 0 || n <= l.batchBytes
}

// OutputPage uses absolute UTF-8 byte offsets so a change of page size is safe.
func OutputPage(text, ref string, offset, size int) (string, error) {
	if offset < 0 || offset > len(text) || offset < len(text) && !utf8.RuneStart(text[offset]) {
		return "", fmt.Errorf("invalid UTF-8 byte offset %d for %d bytes", offset, len(text))
	}
	end := offset + pagePrefixBytes(text[offset:], size)
	if end == offset && end < len(text) {
		return "", fmt.Errorf("invalid UTF-8 at offset %d", offset)
	}
	page := text[offset:end]
	if end < len(text) {
		return fmt.Sprintf("%s\n[bytes %d..%d of %d, exclusive end. Continue with read {\"ref\":%q,\"byte_offset\":%d}]", page, offset, end, len(text), ref, end), nil
	}
	return page, nil
}

func pagePrefixBytes(text string, size int) int {
	end := min(len(text), max(utf8.UTFMax, size))
	for end > 0 && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return end
}

// Images beyond the visible prefix stay in order before the continuation note.
func pageImageOffsets(text string, offsets []int, size int) []int {
	if len(offsets) == 0 {
		return nil
	}
	end := pagePrefixBytes(text, size)
	page := slices.Clone(offsets)
	for i, offset := range page {
		page[i] = min(offset, end)
	}
	return page
}

func PageOutput(ctx context.Context, text string) (string, error) {
	page, _, err := pageOutput(ctx, text)
	return page, err
}

func pageOutput(ctx context.Context, text string) (string, model.ToolOutputReference, error) {
	limits := ToolLimitsFrom(ctx)
	if limits.Store == nil || len(text) <= limits.OutputBytes {
		return text, model.ToolOutputReference{}, nil
	}
	text = strings.ToValidUTF8(text, "\uFFFD")
	ref, err := limits.Store.Put(ctx, text)
	original := model.ToolOutputReference{Bytes: int64(len(text))}
	if err != nil {
		original.SaveError = err.Error()
		return "", original, fmt.Errorf("the tool ran but saving its %d-byte output failed: %w", len(text), err)
	}
	original.Ref = ref
	page, err := OutputPage(text, ref, 0, limits.OutputBytes)
	return page, original, err
}

// PageToolResult keeps the execution status and the first available bytes
// even if the completed operation's output cannot be saved for continuation.
func PageToolResult(ctx context.Context, result ToolResponse) ToolResponse {
	page, original, err := pageOutput(ctx, result.Content)
	// A smaller batch budget can page an already paged response.
	if result.OriginalOutput.Bytes == 0 {
		result.OriginalOutput = original
	}
	if err != nil {
		end := pagePrefixBytes(result.Content, max(result.StatusBytes, ToolLimitsFrom(ctx).OutputBytes))
		page = strings.ToValidUTF8(result.Content[:end], "\uFFFD")
		page += fmt.Sprintf("\n[%v. %d bytes unavailable. Do not repeat the operation to recover output.]", err, len(result.Content)-end)
		result.IsError = true
	}
	if original.Ref != "" {
		result.ImageOffsets = pageImageOffsets(result.Content, result.ImageOffsets, ToolLimitsFrom(ctx).OutputBytes)
	}
	// Page only the transcript. A partial JSON document cannot be used by the script.
	if original.Ref != "" && !result.IsError && result.ScriptValue == nil && len(result.Data) == 0 && ctx.Value(scriptOutputKey{}) == scriptStructured && json.Valid([]byte(result.Content)) {
		result.ScriptValue = json.RawMessage(result.Content)
	}
	result.Content, result.Paged = page, true
	return result
}

func isOutputContinuation(call ToolCallContent) bool {
	if call.ToolName != "read" {
		return false
	}
	var request struct{ Ref string }
	return json.Unmarshal([]byte(call.Input), &request) == nil && request.Ref != ""
}
