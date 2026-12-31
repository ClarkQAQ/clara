package terminal

import (
	"bytes"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestInputCursorUsesDisplayColumns(t *testing.T) {
	for _, test := range []struct {
		name, text string
		width, at  int
		limit      int
		want       tui.Cursor
	}{
		{name: "placeholder", width: 20, want: tui.Cursor{Column: 2}},
		{name: "pinyin", text: "ni hao", width: 20, at: 6, want: tui.Cursor{Column: 8}},
		{name: "middle", text: "abcd", width: 20, at: 2, want: tui.Cursor{Column: 4}},
		{name: "chinese", text: "你好世界", width: 20, at: len("你好"), want: tui.Cursor{Column: 6}},
		{name: "emoji", text: "A👨‍👩‍👧‍👦B", width: 20, at: len("A👨‍👩‍👧‍👦"), want: tui.Cursor{Column: 5}},
		{name: "combining", text: "e\u0301x", width: 20, at: len("e\u0301"), want: tui.Cursor{Column: 3}},
		{name: "soft wrap", text: "abcdefghi", width: 8, at: 8, want: tui.Cursor{Row: 1, Column: 4}},
		{name: "full row", text: "abcdef", width: 8, at: 6, want: tui.Cursor{Row: 1, Column: 2}},
		{name: "full row before newline", text: "abcdef\nghi", width: 8, at: 6, want: tui.Cursor{Row: 1, Column: 2}},
		{name: "newline", text: "你好\nabc", width: 20, at: len("你好\nab"), want: tui.Cursor{Row: 1, Column: 4}},
		{name: "scroll", text: strings.Repeat("line\n", 20) + "tail", width: 20, at: 104, limit: 3, want: tui.Cursor{Row: 2, Column: 6}},
		{name: "narrow", text: "你好", width: 1, at: len("你好"), want: tui.Cursor{Row: 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := painter{Screen: tui.Screen{Width: test.width, Height: 24, Color: true}}
			limit := test.limit
			if limit == 0 {
				limit = 7
			}
			view := p.inputLayout(editor{text: test.text, at: test.at}, "Type here", limit)
			if view.Cursor == nil || *view.Cursor != test.want {
				t.Fatalf("cursor %+v, want %+v; rows %q", view.Cursor, test.want, view.Rows)
			}
			if len(view.Rows) > limit || view.Cursor.Row >= len(view.Rows) {
				t.Fatalf("cursor outside input viewport: %+v", view)
			}
			for _, row := range view.Rows {
				if strings.Contains(row, "\x1b[7m") || tui.Width(tui.StripStyles(row)) > test.width {
					t.Fatalf("simulated cursor or overflowing row: %q", row)
				}
			}
		})
	}
}

func TestQuestionCursorFollowsNotesAndFreeAnswer(t *testing.T) {
	request := wire.QuestionSet{Items: []wire.Question{{ID: "one", Text: "Choose an option", Options: []wire.QuestionOption{{Label: "Yes"}, {Label: "No"}}}}}
	q := newQuestionForm(request)
	p := painter{Screen: tui.Screen{Width: 40, Height: 20}}
	if q.layout(&p).Cursor != nil {
		t.Fatal("selection-only question showed a text cursor")
	}
	q.notesMode = true
	q.drafts[0].notes.replace("你好\nni hao")
	for _, height := range []int{20, 8, 4, 2, 1} {
		p.Height = height
		view := q.layout(&p)
		if view.Cursor == nil || view.Cursor.Row >= len(view.Rows) || !strings.Contains(view.Rows[view.Cursor.Row], "ni hao") || view.Cursor.Column != 10 {
			t.Fatalf("notes cursor lost when clipped to %d rows: %+v", height, view)
		}
	}
	q.notesMode = false
	q.request.Items[0].Options = nil
	if q.layout(&p).Cursor == nil {
		t.Fatal("free answer did not receive the real cursor")
	}
}

func TestComposerCursorSurvivesActivityMenuAndStreaming(t *testing.T) {
	a := testApp(t)
	var output bytes.Buffer
	a.view.Output = &output
	a.run = &core.Run{ID: "cursor-test"}
	a.activity.start()
	a.editor.replace("ni hao")
	tool := session.NewToolActivity(model.ToolCallContent{ToolCallID: "call", ToolName: "read", Input: `{"path":"file.go"}`}, time.Now())
	a.toolGroup = []session.ToolActivity{tool}
	for _, height := range []int{24, 8, 4, 2, 1} {
		a.view.Height = height
		view := a.pane()
		if view.Cursor == nil || view.Cursor.Row >= len(view.Rows) || !strings.Contains(view.Rows[view.Cursor.Row], "ni hao") || len(view.Rows) > height {
			t.Fatalf("composer cursor lost at height %d: %+v", height, view)
		}
	}
	a.view.Height = 24
	a.editor.replace("/mo")
	view := a.pane()
	if !strings.Contains(strings.Join(view.Rows, "\n"), "/model") || !strings.Contains(view.Rows[view.Cursor.Row], "/mo") {
		t.Fatal("command menu moved the composer cursor")
	}
	a.editor.replace("ni hao")
	a.toolGroup = nil
	a.stream = "Streaming reply."
	if err := a.draw(); err != nil {
		t.Fatal(err)
	}
	view = a.pane()
	if a.view.CursorRow() != view.Cursor.Row+2 {
		t.Fatalf("stream tail did not offset real cursor: %d, composer %+v", a.view.CursorRow(), view.Cursor)
	}
	a.picker = &picker{kind: "model", title: "Select model", items: []choice{{label: "demo"}}}
	if a.pane().Cursor != nil {
		t.Fatal("read-only selector retained the composer cursor")
	}
}
