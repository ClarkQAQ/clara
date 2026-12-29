package tui

import "testing"

func TestLayoutOffsetsAndClippingPreserveCursor(t *testing.T) {
	input := Layout{Rows: []string{"input"}, Cursor: &Cursor{Column: 5}}
	view := Layout{Rows: []string{"activity", "border"}}
	view.Append(input)
	view.Rows = append(view.Rows, "footer")
	view = view.Prepend([]string{"stream", "tail"})
	clipped := view.Slice(2, 6)
	if *clipped.Cursor != (Cursor{Row: 2, Column: 5}) || input.Cursor.Row != 0 || view.Cursor.Row != 4 {
		t.Fatalf("cursor offsets or source changed: %+v %+v %+v", input, view, clipped)
	}
	if view.Slice(0, 3).Cursor != nil {
		t.Fatal("clipped input retained a cursor in an unrelated row")
	}
}
