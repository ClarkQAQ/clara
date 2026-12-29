package tui

import (
	"slices"
	"testing"
)

func TestPagerReflowAndEmptyBlocks(t *testing.T) {
	blocks := [][]string{{"1", "2"}, nil, {"3", "4", "5"}, {"", ""}}
	p := NewPager(len(blocks), 2, func(i int) []string { return blocks[i] })
	check := func(page, pages int, rows ...string) {
		t.Helper()
		got := p.Rows()
		if p.Page() != page || p.Pages() != pages || !slices.Equal(got, rows) {
			t.Fatalf("page %d/%d = %q", p.Page(), p.Pages(), got)
		}
	}
	check(3, 3, "4", "5")
	p.GoTo(-1)
	check(1, 3, "1")
	p.GoTo(2)
	check(2, 3, "2", "3")
	blocks[0] = []string{"a", "b", "1", "2"}
	p.Reflow()
	check(3, 4, "2", "3")
	p.GoTo(30)
	check(4, 4, "4", "5")
	clear(blocks)
	p.Reflow()
	check(1, 1)
}

func TestPagerChangedSource(t *testing.T) {
	blocks := [][]string{{"1", "2", "3"}, {"4", "5"}}
	p := NewPager(2, 3, func(i int) []string { return blocks[i] })
	blocks[0] = []string{"fallback"}
	if rows := p.Rows(); p.Pages() != 1 || !slices.Equal(rows, []string{"fallback", "4", "5"}) {
		t.Fatalf("page %d/%d: %q", p.Page(), p.Pages(), rows)
	}
}
