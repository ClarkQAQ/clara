package searchtext

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeAndVisit(t *testing.T) {
	text := Normalize(" \tＦiLe  １２ Ｃafé\n汉字かな 猫 ")
	if text != "file 12 café 汉字かな 猫" {
		t.Fatal(text)
	}
	for _, tc := range []struct {
		mode CJKMode
		want string
	}{
		{CJKPairs, "file 12 café 汉字 字か かな"},
		{CJKIsolated, "file 12 café 汉字 字か かな 猫"},
		{CJKAll, "file 12 café 汉 汉字 字 字か か かな な 猫"},
	} {
		var got []string
		Visit(text, tc.mode, func(word string) { got = append(got, word) })
		if !slices.Equal(got, strings.Fields(tc.want)) {
			t.Errorf("mode %d: %q", tc.mode, got)
		}
	}
}

func TestLongWordPreservesWholeRunes(t *testing.T) {
	word := strings.Repeat("é", 29)
	var got []string
	Visit(word+"ß", CJKPairs, func(token string) { got = append(got, token) })
	if !slices.Equal(got, []string{word, "ß"}) {
		t.Fatalf("tokens = %q", got)
	}
}
