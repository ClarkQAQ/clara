package terminal

import (
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func TestInlineImagesEditAtomicallyAndRenumberInDisplayOrder(t *testing.T) {
	var e editor
	e.replace("前后")
	e.at = len("前")
	e.insertImage(session.Attachment{Filename: "first.png"})
	if items := e.imageAttachments(); len(items) != 1 || e.text != "前[Image #1]后" {
		t.Fatal(e.text, items)
	}
	e.key(tui.Key{Code: "text", Text: "说明"})
	e.key(tui.Key{Code: "home"})
	e.insertImage(session.Attachment{Filename: "second.png"})
	items := e.imageAttachments()
	if e.text != "[Image #1]前[Image #2]说明后" || items[0].Filename != "second.png" || items[1].Filename != "first.png" {
		t.Fatal(e.text, items)
	}
	e.key(tui.Key{Code: "left"})
	if e.at != 0 {
		t.Fatal("left entered an image label", e.at)
	}
	e.key(tui.Key{Code: "right"})
	if e.at != len("[Image #1]") {
		t.Fatal("right entered an image label", e.at)
	}
	e.key(tui.Key{Code: "backspace"})
	items = e.imageAttachments()
	if len(items) != 1 || e.text != "前[Image #1]说明后" || items[0].Filename != "first.png" {
		t.Fatal(e.text, items)
	}
	e.key(tui.Key{Code: "right"})
	e.key(tui.Key{Code: "delete"})
	if len(e.imageAttachments()) != 0 || e.text != "前说明后" {
		t.Fatal("delete split the marker", e.text)
	}
}

func TestPendingImageKeepsItsInsertionAnchorWhileEditing(t *testing.T) {
	a := testApp(t)
	a.editor.replace("前后")
	a.editor.at = len("前")
	a.editor.insertPending("/tmp/image.png")
	a.editor.key(tui.Key{Code: "text", Text: "说明"})
	a.editor.key(tui.Key{Code: "home"})
	a.editor.key(tui.Key{Code: "text", Text: "开始"})
	// Use an error to exercise anchored replacement without reading the system clipboard.
	a.acceptAttachments(attachmentResult{owner: a.conv.Session.ID(), text: "[replacement]"})
	if a.editor.text != "开始前[replacement]说明后" || a.editor.at != len("开始") {
		t.Fatal("asynchronous replacement moved the draft or cursor", a.editor.text, a.editor.at)
	}
	a.editor.insertPending("")
	a.editor.key(tui.Key{Code: "backspace"})
	before := a.editor.text
	a.acceptAttachments(attachmentResult{owner: a.conv.Session.ID(), text: "must not reappear"})
	if a.editor.text != before {
		t.Fatal("deleted loading marker reappeared")
	}
}

func TestInlineImageLayoutPreservesRealCursorAndColorsOnlyAttachments(t *testing.T) {
	var e editor
	e.replace("你好")
	e.insertImage(session.Attachment{Filename: "image.png"})
	e.imageAttachments()
	e.key(tui.Key{Code: "text", Text: "👨‍👩‍👧‍👦"})
	p := painter{Screen: tui.Screen{Width: 60, Height: 10, Color: true}}
	view := p.inputLayout(e, "placeholder", 7)
	if view.Cursor == nil || view.Cursor.Column != 2+tui.Width(e.text) || !strings.Contains(strings.Join(view.Rows, "\n"), tui.Accent+"[Image #1]") {
		t.Fatal(view)
	}
	for _, width := range []int{1, 3, 8, 14} {
		p.Width = width
		e.vertical(-1, max(1, width-2))
		for _, span := range e.images {
			if e.at > span.start && e.at < span.end {
				t.Fatal("vertical movement entered marker", width, e.at)
			}
		}
		view = p.inputLayout(e, "placeholder", 3)
		if view.Cursor == nil || len(view.Rows) > 3 {
			t.Fatal(view)
		}
		for _, line := range view.Rows {
			if tui.Width(tui.StripStyles(line)) > width {
				t.Fatal("wrapped marker overflow", width, line)
			}
		}
	}
	literal := editor{text: "[Image #1]", at: 10}
	literal.key(tui.Key{Code: "backspace"})
	if literal.text != "[Image #1" {
		t.Fatal("ordinary text was treated as an attachment")
	}
}
