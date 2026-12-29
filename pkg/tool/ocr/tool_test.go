package ocr_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"clara/pkg/model"
	"clara/pkg/tool/internal/tooltest"
	"clara/pkg/tool/ocr"
)

func TestToolContinuation(t *testing.T) {
	pages := []ocr.Page{{Number: 1}, {Number: 2}, {Number: 3, FinishReason: "length"}}
	item := ocr.Tool(5, time.Second, func(_ context.Context, in ocr.Input) ([]ocr.Page, int, error) {
		if in.Purpose != ocr.Text || in.Path != "/report.pdf" {
			t.Fatalf("read input = %+v", in)
		}
		return pages, 2, nil
	})
	for _, tc := range []struct {
		start, limit, next int
		want               []ocr.Page
	}{
		{0, 5, 3, pages[:2]},
		{3, 0, 0, pages[2:]},
		{2, 1, 3, pages[1:2]},
	} {
		result := tooltest.Call(t, item, ocr.Input{Path: "/report.pdf", StartPage: tc.start, Limit: tc.limit})
		var got ocr.PageBatch
		if err := json.Unmarshal([]byte(result.Content), &got); err != nil || got.PageCount != len(pages) || got.NextPage != tc.next || !slices.Equal(got.Pages, tc.want) {
			t.Fatalf("start %d, limit %d: %s, %v", tc.start, tc.limit, result.Content, err)
		}
	}
	if !tooltest.Call(t, item, ocr.Input{Path: "/report.pdf", StartPage: 4}).IsError {
		t.Fatal("accepted page beyond the end")
	}
}

func TestToolRequiresProgress(t *testing.T) {
	for _, n := range []int{-1, 0} {
		item := ocr.Tool(5, time.Second, func(context.Context, ocr.Input) ([]ocr.Page, int, error) {
			return []ocr.Page{{Number: 1}}, n, nil
		})
		if _, err := item.Run(t.Context(), model.ToolCall{Input: `{"path":"/report.pdf"}`}); err == nil {
			t.Errorf("accepted batch size %d", n)
		}
	}
}
