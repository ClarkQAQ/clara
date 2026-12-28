package core

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"clara/pkg/model"
)

const DefaultWebQueryRunes = 1024

// OutputStore keeps immutable tool results in the host's conversation scope.
type OutputStore interface {
	Put(ctx context.Context, text string) (string, error)
	Get(ctx context.Context, ref string) (string, error)
}

type ToolLimits struct {
	Timeout, TaskWait         time.Duration
	Parallel, OutputBytes     int
	WebQueryRunes, WebResults int
	Store                     OutputStore
	checkpointBytes           int
}

type toolLimitsKey struct{}

func WithToolLimits(ctx context.Context, limits ToolLimits) context.Context {
	return context.WithValue(ctx, toolLimitsKey{}, limits)
}

func ToolLimitsFrom(ctx context.Context) ToolLimits {
	limits, _ := ctx.Value(toolLimitsKey{}).(ToolLimits)
	if limits.Timeout <= 0 {
		limits.Timeout = 10 * time.Minute
	}
	if limits.TaskWait <= 0 {
		limits.TaskWait = 10 * time.Minute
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

// A batch may contain previously paged task reports or file rules whose size
// is independent of this step's page size. Reserve room for the prompt window
// and account for the largest JSON escape for one byte.
func (l ToolLimits) forBatch(count int) ToolLimits {
	if count > 1 && l.Store != nil {
		const jsonEscapeBytes = len(`\u0000`)
		l.checkpointBytes = max(utf8.UTFMax, (MaxStateBytes-MaxContextStateBytes)/count/jsonEscapeBytes)
		l.OutputBytes = max(utf8.UTFMax, min(l.OutputBytes/count, l.checkpointBytes/2))
	}
	return l
}

// FitsCheckpoint reports whether a self-paged tool result fits this batch.
func (l ToolLimits) FitsCheckpoint(n int) bool {
	return l.checkpointBytes == 0 || n <= l.checkpointBytes
}

// OutputPage uses absolute UTF-8 byte offsets so a change of page size is safe.
func OutputPage(text, ref string, offset, size int) (string, error) {
	if offset < 0 || offset > len(text) || offset < len(text) && !utf8.RuneStart(text[offset]) {
		return "", fmt.Errorf("invalid UTF-8 byte offset %d for %d bytes", offset, len(text))
	}
	end := offset + min(len(text)-offset, max(utf8.UTFMax, size))
	for end > offset && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	if end == offset && end < len(text) {
		return "", fmt.Errorf("invalid UTF-8 at offset %d", offset)
	}
	page := text[offset:end]
	if end < len(text) {
		return fmt.Sprintf("%s\n[bytes %d..%d of %d, exclusive end. Continue with read_output {\"ref\":%q,\"offset\":%d}]", page, offset, end, len(text), ref, end), nil
	}
	return page, nil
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
	// A smaller batch checkpoint can page an already paged response.
	if result.OriginalOutput.Bytes == 0 {
		result.OriginalOutput = original
	}
	if err != nil {
		end := min(len(result.Content), max(result.StatusBytes, ToolLimitsFrom(ctx).OutputBytes, utf8.UTFMax))
		for end > 0 && end < len(result.Content) && !utf8.RuneStart(result.Content[end]) {
			end--
		}
		page = strings.ToValidUTF8(result.Content[:end], "\uFFFD")
		page += fmt.Sprintf("\n[%v. %d bytes unavailable. Do not repeat the operation to recover output.]", err, len(result.Content)-end)
		result.IsError = true
	}
	result.Content, result.Paged = page, true
	return result
}
