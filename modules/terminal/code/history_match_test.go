package terminal

import (
	"slices"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/util/searchtext"
)

func TestMatchInputHistoryOrder(t *testing.T) {
	entries := []session.InputHistoryEntry{
		{Text: "Fix tests", SessionID: "old-session"},
		{Text: "see FIX\n\t\u2003Tests below", Kind: "prompt", SessionID: "this-session"},
		{Text: "fix the failing tests", Kind: "prompt"},
		{Text: "first inspect tests", Kind: "prompt"},
		{Text: "tests fix", Kind: "prompt"},
		{Text: "fix more tests", Kind: "prompt"},
	}
	if got, want := searchtext.MatchHistory(entries, " \u00a0fIx  tEsTs \n", historyText), []int{1, 0, 5, 2}; !slices.Equal(got, want) {
		t.Fatalf("matches = %v, want %v", got, want)
	}
}

func TestMatchInputHistoryIncludesExistingKinds(t *testing.T) {
	entries := []session.InputHistoryEntry{
		{Text: "/status", Kind: "command"},
		{Text: "legacy entry"},
		{Attachments: []session.Attachment{{Filename: "fixture.png"}}},
	}
	for _, test := range []struct {
		query string
		want  []int
	}{
		{query: "", want: []int{2, 1, 0}},
		{query: "\t\u3000", want: []int{2, 1, 0}},
		{query: "sts", want: []int{0}},
		{query: "legacy", want: []int{1}},
		{query: "missing"},
	} {
		if got := searchtext.MatchHistory(entries, test.query, historyText); !slices.Equal(got, test.want) {
			t.Errorf("query %q matched %v, want %v", test.query, got, test.want)
		}
	}
}
