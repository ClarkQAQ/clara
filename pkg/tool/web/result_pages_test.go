package web

import (
	"strings"
	"testing"

	"clara/pkg/core"
)

func TestWebSearchInheritsConfiguredBoundaries(t *testing.T) {
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{WebQueryRunes: 1500, WebResults: 75})
	request := Request{Query: strings.Repeat("搜", 1500), Count: 75}
	got, err := normalizeWebSearchRequest(ctx, request)
	if err != nil || got != request {
		t.Fatalf("got %d results, %v", got.Count, err)
	}
	request.Count++
	if _, err := normalizeWebSearchRequest(ctx, request); err == nil {
		t.Fatal("silently clamped the requested count")
	}
	request.Count = 1
	request.Query += "搜"
	if _, err := normalizeWebSearchRequest(ctx, request); err == nil {
		t.Fatal("unexpected result for oversized query")
	}
}
