package utf8util

import "testing"

func TestSplitCharacterBoundaries(t *testing.T) {
	for _, r := range "é国🌏" {
		text := "a" + string(r)
		for n := 1; n < len(text); n++ {
			if got := CompleteEnd([]byte(text[:n])); got != 1 {
				t.Errorf("%q at %d: complete=%d", text, n, got)
			}
			if got := Excerpt(text, n); got != "a…" {
				t.Errorf("%q at %d: excerpt=%q", text, n, got)
			}
		}
		if CompleteEnd([]byte(text)) != len(text) || Excerpt(text, len(text)) != text {
			t.Errorf("lost complete rune in %q", text)
		}
	}
	if CompleteEnd(nil) != 0 || CompleteEnd([]byte{0xff}) != 1 {
		t.Fatal("empty or invalid input held for another chunk")
	}
}
