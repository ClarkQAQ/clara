package cli

import (
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestInlineIdleAndResizeConPTY(t *testing.T) {
	pty := startConPTY(t)
	pty.await(t, 0, conPTYModeSeeded)
	startupMark := len(pty.output(t))
	pty.send(t, "\r")
	pty.await(t, startupMark, "Ready")
	pty.awaitQuiet(t)

	mark := len(pty.output(t))
	pty.send(t, "\x1b[200~你好🚀\r\n第二行\x1b[201~")
	pty.await(t, mark, "你好🚀")
	pty.await(t, mark, "第二行")
	pty.awaitQuiet(t)
	if output := pty.output(t)[mark:]; strings.Contains(output, "Demo response:") {
		t.Fatalf("pasted text submitted before Enter: %q", output)
	}

	mark = len(pty.output(t))
	pty.send(t, "\r")
	const reply = "Demo response: 你好🚀"
	pty.await(t, mark, reply)
	pty.await(t, mark, "Ready")
	pty.awaitQuiet(t)

	mark = len(pty.output(t))
	const width = 38
	if err := windows.ResizePseudoConsole(pty.console, windows.Coord{X: width, Y: 14}); err != nil {
		t.Fatal(err)
	}
	pty.await(t, mark, reply)
	pty.await(t, mark, "╭"+strings.Repeat("─", width-2)+"╮")
	pty.await(t, mark, "Ready")
	pty.awaitQuiet(t)

	activeOutput := pty.output(t)[startupMark:]
	if strings.Contains(activeOutput, "\x1b[?1003h") || strings.Contains(activeOutput, "\x1b[?1003;1006h") {
		t.Fatalf("CLI enabled ConPTY mouse reporting: %q", activeOutput)
	}

	pty.send(t, "/exit\r")
	if state, err := windows.WaitForSingleObject(pty.process, 6000); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("CLI did not exit after /exit: state %d, %v", state, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pty.process, &code); err != nil || code != 0 {
		t.Fatalf("CLI exit: code %d, %v; output %q", code, err, pty.output(t))
	}
}

const (
	conPTYCaptureLimit = 256 << 10
	conPTYChildEnv     = "CLARA_CODE_TEST_CONPTY_CHILD"
	conPTYModeSeeded   = "ConPTY input mode seeded"
)

func TestConPTYCLIChild(t *testing.T) {
	if os.Getenv(conPTYChildEnv) != "1" {
		t.Skip("subprocess fixture")
	}
	in := windows.Handle(os.Stdin.Fd())
	var seeded uint32
	if err := windows.GetConsoleMode(in, &seeded); err != nil {
		t.Fatal(err)
	}
	const mouseFlags = windows.ENABLE_EXTENDED_FLAGS | windows.ENABLE_MOUSE_INPUT | windows.ENABLE_QUICK_EDIT_MODE
	if err := windows.SetConsoleMode(in, seeded|mouseFlags); err != nil {
		t.Fatal(err)
	}
	if err := windows.GetConsoleMode(in, &seeded); err != nil || seeded&mouseFlags != mouseFlags {
		t.Fatalf("seed console input mode: %#x, %v", seeded, err)
	}
	if _, err := io.WriteString(os.Stdout, conPTYModeSeeded+"\r\n"); err != nil {
		t.Fatal(err)
	}
	// Wait until the parent has captured the seed marker before starting the CLI.
	var input [4]uint16
	var read uint32
	if err := windows.ReadConsole(in, &input[0], uint32(len(input)), &read, nil); err != nil || read == 0 {
		t.Fatalf("wait for parent: %d characters, %v", read, err)
	}
	if err := Run(t.Context(), []string{"--demo"}, os.Stdin, os.Stdout, os.Stderr, "test"); err != nil {
		t.Fatal(err)
	}
	var restored uint32
	if err := windows.GetConsoleMode(in, &restored); err != nil || restored != seeded {
		t.Fatalf("restored console input mode: got %#x, want %#x, %v", restored, seeded, err)
	}
}

type conPTY struct {
	console, process windows.Handle
	input            *os.File
	mu               sync.Mutex
	data             []byte
	bytesRead        int
}

func startConPTY(t *testing.T) *conPTY {
	t.Helper()
	cwd := t.TempDir()
	t.Setenv(conPTYChildEnv, "1")
	t.Setenv("CLARA_CODE_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")

	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inRead.Close()
	t.Cleanup(func() { _ = inWrite.Close() })
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer outWrite.Close()

	p := &conPTY{input: inWrite}
	if err := windows.CreatePseudoConsole(windows.Coord{X: 80, Y: 24}, windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &p.console); err != nil {
		_ = outRead.Close()
		t.Fatal(err)
	}
	_ = inRead.Close()
	_ = outWrite.Close()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		p.capture(outRead)
	}()
	t.Cleanup(func() {
		if p.process != 0 {
			_ = windows.TerminateProcess(p.process, 1)
			_, _ = windows.WaitForSingleObject(p.process, 3000)
			_ = windows.CloseHandle(p.process)
		}
		_ = inWrite.Close()
		// ConPTY can still write a final frame while closing.
		closed := make(chan struct{})
		go func() {
			windows.ClosePseudoConsole(p.console)
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Error("ConPTY did not close")
		}
		_ = outRead.Close()
		select {
		case <-drained:
		case <-time.After(3 * time.Second):
			t.Error("ConPTY output reader did not stop")
		}
	})

	attribs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer attribs.Delete()
	update := windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")
	// The pseudo-console attribute takes the HPCON value itself.
	ok, _, updateErr := update.Call(uintptr(unsafe.Pointer(attribs.List())), 0, windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(p.console), unsafe.Sizeof(p.console), 0, 0)
	runtime.KeepAlive(attribs)
	if ok == 0 {
		t.Fatal(updateErr)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "-test.run=^TestConPTYCLIChild$"}))
	if err != nil {
		t.Fatal(err)
	}
	directory, err := windows.UTF16PtrFromString(cwd)
	if err != nil {
		t.Fatal(err)
	}
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attribs.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var process windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, directory, &startup.StartupInfo, &process); err != nil {
		t.Fatal(err)
	}
	_ = windows.CloseHandle(process.Thread)
	p.process = process.Process
	return p
}

func (p *conPTY) capture(out io.Reader) {
	var data [4096]byte
	for {
		n, err := out.Read(data[:])
		p.mu.Lock()
		p.bytesRead += n
		p.data = append(p.data, data[:min(n, conPTYCaptureLimit-len(p.data))]...)
		p.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (p *conPTY) output(t *testing.T) string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bytesRead > conPTYCaptureLimit {
		t.Fatalf("ConPTY output exceeded %d bytes", conPTYCaptureLimit)
	}
	return string(p.data)
}

func (p *conPTY) send(t *testing.T, input string) {
	t.Helper()
	if _, err := io.WriteString(p.input, input); err != nil {
		t.Fatal(err)
	}
}

func (p *conPTY) await(t *testing.T, after int, needle string) {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		if strings.Contains(p.output(t)[after:], needle) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("ConPTY did not show %q: %q", needle, p.output(t)[after:])
}

func (p *conPTY) awaitQuiet(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		mark := len(p.output(t))
		time.Sleep(100 * time.Millisecond)
		if len(p.output(t)) != mark {
			continue
		}
		// Allow enough time to catch retries of a ConPTY cursor query.
		time.Sleep(750 * time.Millisecond)
		if output := p.output(t)[mark:]; output != "" {
			t.Fatalf("unexpected ConPTY output while idle: %q", output)
		}
		return
	}
	t.Fatal("ConPTY never entered a quiet state")
}
