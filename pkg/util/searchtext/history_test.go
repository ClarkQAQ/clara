package searchtext

import (
	"slices"
	"testing"
)

func TestMatchInputHistoryUnicode(t *testing.T) {
	entries := []string{
		"修复旧记录\n和测试",
		"解析 ς K K",
		"解析 σ alone",
		"解析 Α Σ K K",
	}
	for _, test := range []struct {
		query string
		want  []int
	}{
		{query: "修旧测", want: []int{0}},
		{query: "测修"},
		{query: "Σ k K", want: []int{3, 1}},
		{query: "解析σKk", want: []int{3, 1}},
	} {
		if got := MatchHistory(entries, test.query, func(text string) string { return text }); !slices.Equal(got, test.want) {
			t.Errorf("query %q matched %v, want %v", test.query, got, test.want)
		}
	}
}
