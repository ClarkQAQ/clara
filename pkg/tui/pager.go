package tui

import "sort"

// Pager indexes wrapped blocks from the end, so the last page stays full.
// It retains the row counts and at most one rendered block.
type Pager struct {
	render    func(int) []string
	ends      []int
	cached    int
	rows      []string
	length    int
	pageLines int
	page      int
	pages     int
}

// NewPager opens on the last page. The renderer returns the rows of one
// zero-based block and must be stable between reflows. pageLines must be positive.
func NewPager(blocks, pageLines int, render func(int) []string) *Pager {
	if pageLines <= 0 {
		panic("pageLines must be positive")
	}
	p := &Pager{render: render, ends: make([]int, blocks), pageLines: pageLines}
	p.Reflow()
	return p
}

func (p *Pager) Page() int      { return p.page }
func (p *Pager) Pages() int     { return p.pages }
func (p *Pager) PageLines() int { return p.pageLines }

// GoTo selects a one-based page, stopping at the first or last page.
func (p *Pager) GoTo(page int) {
	p.page = min(p.pages, max(1, page))
}

func (p *Pager) blockRows(i int) []string {
	if p.cached != i {
		p.rows = p.render(i)
		p.cached = i
	}
	return p.rows
}

func (p *Pager) blockStart(i int) int {
	if i == 0 {
		return 0
	}
	return p.ends[i-1]
}

// Reflow reindexes the blocks after a width or content change. It keeps the
// first and last pages pinned, or anchors the middle row to its source block.
func (p *Pager) Reflow() {
	anchor, offset, count := 0, 0, 0
	if p.page > 1 && p.page < p.pages {
		row := p.length - (p.pages-p.page)*p.pageLines - (p.pageLines+1)/2
		anchor = sort.SearchInts(p.ends, row+1)
		base := p.blockStart(anchor)
		offset, count = row-base, p.ends[anchor]-base
	}
	p.cached = -1
	p.length = 0
	total := 0
	for i := range p.ends {
		block := p.blockRows(i)
		total += len(block)
		p.ends[i] = total
		for j := len(block) - 1; j >= 0; j-- {
			if block[j] != "" {
				p.length = total - len(block) + j + 1
				break
			}
		}
	}
	pages := max(1, 1+(p.length-1)/p.pageLines)
	if p.page == p.pages {
		p.page = pages
	} else if count > 0 {
		base := p.blockStart(anchor)
		row := base + offset*(p.ends[anchor]-base)/count
		p.page = pages - max(0, p.length-1-row)/p.pageLines
	}
	p.pages = pages
}

// Rows returns the selected page without trailing blanks at the end of the source.
func (p *Pager) Rows() []string {
retry:
	for {
		end := p.length - (p.pages-p.page)*p.pageLines
		start := max(0, end-p.pageLines)
		var rows []string
		for i := sort.SearchInts(p.ends, start+1); start < end && i < len(p.ends); i++ {
			block := p.blockRows(i)
			base := p.blockStart(i)
			if base+len(block) != p.ends[i] {
				// A source became unavailable and rendered its fallback preview.
				p.Reflow()
				continue retry
			}
			stop := min(end, p.ends[i])
			rows = append(rows, block[start-base:stop-base]...)
			start = stop
		}
		return rows
	}
}
