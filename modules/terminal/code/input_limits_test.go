package terminal

import (
	"strings"
	"testing"

	"clara/pkg/tui"
)

func TestLongPasteAndInputErrorPreserveDraft(t *testing.T) {
	original := strings.Repeat("a", 256<<10-1) + "界" + strings.Repeat("文", 100000)
	var d tui.Decoder
	var a app
	a.host.Config.TUI.InputBytes = 512 << 10
	data := []byte("\x1b[200~" + original + "\x1b[201~")
	for len(data) > 0 {
		n := min(len(data), 1025)
		d.Feed(data[:n], false, func(input tui.Key) {
			if input.Code != "paste" {
				t.Fatalf("unexpected key %s", input.Code)
			}
			a.editor.key(input)
		})
		data = data[n:]
	}
	if a.editor.text != original {
		t.Fatalf("paste kept %d of %d bytes", len(a.editor.text), len(original))
	}
	a.handle(tui.Key{Code: "enter"})
	if a.editor.text != original || !strings.Contains(a.hint, "input_bytes") {
		t.Fatal("submission failed without preserving draft or reporting effective limit")
	}
}
