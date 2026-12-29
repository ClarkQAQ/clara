package files

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"clara/pkg/util/utf8util"
	"github.com/sergi/go-diff/diffmatchpatch"
)

type Change struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Kind      string `json:"kind"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Diff      string `json:"diff,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type taskChangesKey struct{}
type Changes struct {
	mu    sync.Mutex
	files []taskEdit
}

type taskEdit struct{ from, to, before, after string }

func trackTaskEdit(ctx context.Context, change taskEdit) {
	c, _ := ctx.Value(taskChangesKey{}).(*Changes)
	if c == nil {
		return
	}
	change.before = normalizeLF(strings.TrimPrefix(change.before, "\ufeff"))
	change.after = normalizeLF(strings.TrimPrefix(change.after, "\ufeff"))
	c.mu.Lock()
	defer c.mu.Unlock()
	// Join only contiguous versions. A different before-image belongs to another writer.
	for i := len(c.files) - 1; i >= 0; i-- {
		f := &c.files[i]
		if (change.from != "" && f.to == change.from) || (change.from == "" && f.to == "" && f.from == change.to) {
			if f.after == change.before {
				f.to, f.after = change.to, change.after
				return
			}
			break
		}
	}
	c.files = append(c.files, change)
}

func (c *Changes) Take() []Change {
	c.mu.Lock()
	files := c.files
	c.files = nil
	c.mu.Unlock()
	var changes []Change
	for _, f := range files {
		if f.from == f.to && f.before == f.after {
			continue
		}
		change := Change{Path: f.to, Kind: "modified"}
		switch {
		case f.from == "":
			change.Kind = "created"
		case f.to == "":
			change.Kind, change.Path = "deleted", f.from
		case f.from != f.to:
			change.Kind, change.OldPath = "renamed", f.from
		}
		change.patch(f.before, f.after)
		changes = append(changes, change)
	}
	return changes
}

func (c *Change) patch(before, after string) {
	if before == after {
		return
	}
	if strings.ContainsRune(before, 0) || strings.ContainsRune(after, 0) {
		c.Truncated = true
		return
	}
	lines := func(s string) int {
		n := strings.Count(s, "\n")
		if s != "" && !strings.HasSuffix(s, "\n") {
			n++
		}
		return n
	}
	var out strings.Builder
	chunks := lineDiff(before, after, time.Second)
	old, newLine := 0, 0
	for i := 0; i < len(chunks); {
		if chunks[i].Type == diffmatchpatch.DiffEqual {
			n := lines(chunks[i].Text)
			old += n
			newLine += n
			i++
			continue
		}
		first := i
		minus, plus := 0, 0
		for i < len(chunks) && chunks[i].Type != diffmatchpatch.DiffEqual {
			if chunks[i].Type == diffmatchpatch.DiffDelete {
				minus += lines(chunks[i].Text)
			} else {
				plus += lines(chunks[i].Text)
			}
			i++
		}
		if out.Len() < 96<<10 {
			fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", old+min(1, minus), minus, newLine+min(1, plus), plus)
			for _, chunk := range chunks[first:i] {
				prefix := "+"
				if chunk.Type == diffmatchpatch.DiffDelete {
					prefix = "-"
				}
				for line := range strings.SplitAfterSeq(chunk.Text, "\n") {
					if line == "" {
						continue
					}
					if out.Len() >= 96<<10 {
						c.Truncated = true
						break
					}
					out.WriteString(prefix)
					out.WriteString(line)
					if !strings.HasSuffix(line, "\n") {
						out.WriteString("\n\\ No newline at end of file\n")
					}
				}
			}
		} else {
			c.Truncated = true
		}
		old += minus
		newLine += plus
		c.Removed += minus
		c.Added += plus
	}
	c.Truncated = c.Truncated || out.Len() > 96<<10
	c.Diff = utf8util.Excerpt(out.String(), 96<<10)
}

// WithChanges captures writes and edits made through the returned context.
func WithChanges(ctx context.Context, changes *Changes) context.Context {
	return context.WithValue(ctx, taskChangesKey{}, changes)
}
