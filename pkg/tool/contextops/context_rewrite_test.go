package contextops

import (
	"context"
	"testing"

	"clara/pkg/tool"
	"clara/pkg/tool/internal/tooltest"
)

func TestRewriteActions(t *testing.T) {
	items := RewriteTools(func(_ context.Context, action string) (tool.Result, error) { return tool.TextResult(action), nil })
	if len(items) != 2 {
		t.Fatalf("got %d rewrite tools", len(items))
	}
	for i, action := range []string{"compress", "fold"} {
		result := tooltest.Call(t, items[i], struct{}{})
		if items[i].Info().Name != "clara__context__"+action || result.Content != action {
			t.Errorf("%s dispatched as %q", items[i].Info().Name, result.Content)
		}
	}
}
