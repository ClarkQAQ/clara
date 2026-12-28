package terminal

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	cancelConsoleRead    = kernel32.NewProc("CancelSynchronousIo")
	readConsoleInputProc = kernel32.NewProc("ReadConsoleInputW")
)

// INPUT_RECORD has a two-byte event type and a four-byte-aligned 16-byte union.
// Only the KEY_EVENT_RECORD member is needed; resize records just signal a size check.
type consoleInputRecord struct {
	eventType    uint16
	keyDown      int32
	repeatCount  uint16
	virtualKey   uint16
	_            uint16 // virtual scan code
	character    uint16
	controlState uint32
}

func (r consoleInputRecord) keyText() (uint16, int) {
	if r.eventType != windows.KEY_EVENT || r.character == 0 || (r.keyDown == 0 && r.virtualKey != windows.VK_MENU) {
		return 0, 0
	}
	const (
		altNumpadBit       = 0x04000000
		useGlyphCharacters = 0x00000004
	)
	if r.keyDown == 0 && r.controlState&altNumpadBit != 0 {
		// ReadConsole decodes legacy Alt+Numpad bytes with the output code page.
		codePage, err := windows.GetConsoleOutputCP()
		if err != nil {
			return 0, 0
		}
		encoded := [2]byte{byte(r.character >> 8), byte(r.character)}
		start := 0
		if encoded[0] == 0 {
			start = 1
		}
		if n, _ := windows.MultiByteToWideChar(codePage, useGlyphCharacters, &encoded[start], int32(len(encoded)-start), &r.character, 1); n != 1 {
			return 0, 0
		}
	}
	return r.character, max(1, int(r.repeatCount))
}

func takeConsoleText(data []uint16, final bool) (string, []uint16) {
	count := len(data)
	if !final && count > 0 && data[count-1] >= 0xd800 && data[count-1] <= 0xdbff {
		count--
	}
	text := string(utf16.Decode(data[:count]))
	copy(data, data[count:])
	return text, data[:len(data)-count]
}

func readInput(ctx context.Context, file *os.File, keys chan<- key, failure chan<- error, resizes chan<- os.Signal, raw *atomic.Bool) {
	defer close(keys)
	type chunk struct {
		data []byte
		err  error
	}
	chunks := make(chan chunk)
	ready := make(chan windows.Handle, 1)
	done := make(chan struct{})
	released := make(chan struct{})
	ctx, stop := context.WithCancel(ctx)
	go func() {
		runtime.LockOSThread()
		defer func() {
			close(done)
			<-released
			runtime.UnlockOSThread()
		}()
		var thread windows.Handle
		process := windows.CurrentProcess()
		err := windows.DuplicateHandle(process, windows.CurrentThread(), process, &thread, 0, false, windows.DUPLICATE_SAME_ACCESS)
		ready <- thread
		if err != nil {
			select {
			case chunks <- chunk{err: err}:
			case <-ctx.Done():
			}
			return
		}
		console := windows.Handle(file.Fd())
		var records [256]consoleInputRecord
		var buffer [4097]uint16
		data := buffer[:0]
		sendText := func(err error) bool {
			var text string
			text, data = takeConsoleText(data, err != nil)
			if text == "" && err == nil {
				return true
			}
			select {
			case chunks <- chunk{data: []byte(text), err: err}:
				return true
			case <-ctx.Done():
				return false
			}
		}
		for ctx.Err() == nil {
			var n uint32
			ok, _, readErr := readConsoleInputProc.Call(uintptr(console), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&n)))
			if ok == 0 {
				sendText(readErr)
				return
			}
			if n == 0 {
				sendText(io.EOF)
				return
			}
			for _, record := range records[:n] {
				if record.eventType == windows.WINDOW_BUFFER_SIZE_EVENT {
					select {
					case resizes <- nil:
					default:
					}
					continue
				}
				character, repeat := record.keyText()
				for range repeat {
					data = append(data, character)
					if len(data) == cap(data) && !sendText(nil) {
						return
					}
				}
			}
			if !sendText(nil) {
				return
			}
		}
	}()
	thread := <-ready
	defer func() {
		stop()
		defer close(released)
		if thread == 0 {
			<-done
			return
		}
		defer windows.CloseHandle(thread)
		// Repeat to cover cancellation between the context check and Read.
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			_, _, _ = cancelConsoleRead.Call(uintptr(thread))
			select {
			case <-done:
				return
			case <-ticker.C:
			}
		}
	}()

	parser := decoder{raw: raw}
	emit := func(input key) {
		select {
		case keys <- input:
		case <-ctx.Done():
		}
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	timer.Stop()
	var timeout <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeout:
			parser.feed(nil, true, emit)
			timeout = nil
		case part := <-chunks:
			parser.feed(part.data, false, emit)
			if part.err != nil {
				if !errors.Is(part.err, io.EOF) && ctx.Err() == nil {
					failure <- part.err
				}
				return
			}
			timer.Stop()
			timeout = nil
			if len(parser.buffer) > 0 && !parser.pasting {
				timer.Reset(35 * time.Millisecond)
				timeout = timer.C
			}
		}
	}
}
