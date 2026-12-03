package terminal

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestConsoleInputRecordLayout(t *testing.T) {
	var record consoleInputRecord
	if unsafe.Sizeof(record) != 20 || unsafe.Offsetof(record.keyDown) != 4 ||
		unsafe.Offsetof(record.character) != 14 || unsafe.Offsetof(record.controlState) != 16 {
		t.Fatal("input record does not match the Windows INPUT_RECORD layout")
	}
}

func TestConsoleInputKeyText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record consoleInputRecord
		char   uint16
		repeat int
	}{
		{"repeated key", consoleInputRecord{eventType: windows.KEY_EVENT, keyDown: 1, repeatCount: 3, character: 'a'}, 'a', 3},
		{"missing repeat count", consoleInputRecord{eventType: windows.KEY_EVENT, keyDown: 1, character: '好'}, '好', 1},
		{"key release", consoleInputRecord{eventType: windows.KEY_EVENT, virtualKey: 'A', character: 'a'}, 0, 0},
		{"Alt+Numpad", consoleInputRecord{eventType: windows.KEY_EVENT, virtualKey: windows.VK_MENU, character: 'é'}, 'é', 1},
		{"navigation record", consoleInputRecord{eventType: windows.KEY_EVENT, keyDown: 1, virtualKey: windows.VK_LEFT}, 0, 0},
		{"resize record", consoleInputRecord{eventType: windows.WINDOW_BUFFER_SIZE_EVENT}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if char, repeat := tc.record.keyText(); char != tc.char || repeat != tc.repeat {
				t.Fatalf("got character %#x × %d, want %#x × %d", char, repeat, tc.char, tc.repeat)
			}
		})
	}
}

func TestConsoleInputTextAcrossReads(t *testing.T) {
	text, pending := takeConsoleText([]uint16{'a', 0xd83d}, false)
	if text != "a" || len(pending) != 1 || pending[0] != 0xd83d {
		t.Fatalf("got %q with pending %x", text, pending)
	}
	text, pending = takeConsoleText(append(pending, 0xde42, '好'), false)
	if text != "🙂好" || len(pending) != 0 {
		t.Fatalf("got %q with pending %x", text, pending)
	}
}
