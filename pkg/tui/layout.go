package tui

type Cursor struct {
	Row, Column int
}

type Layout struct {
	Rows   []string
	Cursor *Cursor
}

func (v *Layout) Append(other Layout) {
	if other.Cursor != nil {
		v.Cursor = &Cursor{Row: len(v.Rows) + other.Cursor.Row, Column: other.Cursor.Column}
	}
	v.Rows = append(v.Rows, other.Rows...)
}

func (v Layout) Prepend(rows []string) Layout {
	if v.Cursor != nil {
		v.Cursor = &Cursor{Row: len(rows) + v.Cursor.Row, Column: v.Cursor.Column}
	}
	v.Rows = append(rows, v.Rows...)
	return v
}

func (v Layout) Slice(start, end int) Layout {
	start = min(max(0, start), len(v.Rows))
	end = min(max(start, end), len(v.Rows))
	if v.Cursor != nil {
		if v.Cursor.Row >= start && v.Cursor.Row < end {
			v.Cursor = &Cursor{Row: v.Cursor.Row - start, Column: v.Cursor.Column}
		} else {
			v.Cursor = nil
		}
	}
	v.Rows = v.Rows[start:end]
	return v
}
