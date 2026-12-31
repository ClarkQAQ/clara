package terminal_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/internal/sshtest"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
	"golang.org/x/crypto/ssh"
)

func TestMain(m *testing.M) {
	if terminal.RunHost() {
		return
	}
	os.Exit(m.Run())
}

type windowResult struct {
	Terminal, Output, Waited, Status, Opener, Foreground string
	Name, Control                                        string
	ForegroundUnknown                                    bool
	Window, Cols, Rows, Skipped                          int
	Running, Screen, Unread                              bool
	ExitCode                                             *int
	NextOffset                                           int64
}

func terminalAction(t *testing.T, m *terminal.Manager, actor, input string) windowResult {
	t.Helper()
	data, err := m.Action(t.Context(), actor, false, []byte(input))
	if err != nil {
		t.Fatalf("%s: %v", input, err)
	}
	var result windowResult
	if err = json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func terminalCall(t *testing.T, m *terminal.Manager, op, key, input string) tool.Result {
	t.Helper()
	for _, item := range m.Tools() {
		if !terminal.IsTool(item.Info().Name) {
			t.Fatal("not a terminal tool", item.Info())
		}
		if !strings.HasSuffix(item.Info().Name, "__"+op) {
			continue
		}
		answer, err := item.Run(t.Context(), model.ToolCall{ID: key, Input: input})
		if err != nil || answer.IsError {
			t.Fatalf("%s %s: %s, %v", op, input, answer.Content, err)
		}
		return answer
	}
	t.Fatal("missing terminal tool", op)
	return tool.Result{}
}

func TestTerminalRejectedRestartKeepsWindow(t *testing.T) {
	var saved []byte
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op != "open" {
			t.Fatalf("unexpected action %s", r.Op)
		}
		return terminal.Frame{Output: []byte("saved"), Accepted: true}, nil
	}, func(state []byte) error { saved = state; return nil })
	old := terminalAction(t, m, "viewer", `{"op":"open","cwd":"local:///mnt","wait":"none"}`)
	m = terminal.NewManager(func(context.Context, terminal.Request) (terminal.Frame, error) {
		t.Fatal("rejected action reached backend")
		return terminal.Frame{}, nil
	}, nil)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	m.SetValidateOpen(func(cwd string) error {
		if cwd == "local:///mnt" {
			return errs.ErrUnsupported
		}
		return nil
	})
	for _, input := range []string{`{"op":"restart","window":1,"cwd":"device://host"}`, `{"op":"open","cwd":"local:///mnt"}`} {
		if _, err := m.Action(t.Context(), "viewer", false, []byte(input)); !errors.Is(err, errs.ErrUnsupported) {
			t.Fatalf("action %s: %v", input, err)
		}
	}
	got := terminalAction(t, m, "viewer", `{"op":"read","window":1,"offset":0}`)
	if got.Terminal != old.Terminal || got.Output != "saved" || len(m.Windows) != 1 {
		t.Fatalf("window changed: %+v", got)
	}
}

func TestTerminalSharedCursorReplayAndWait(t *testing.T) {
	var log string
	var sends int
	var saved []byte
	backend := func(ctx context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "send" {
			sends++
			log += r.Input
		}
		if r.Op == "open" {
			log = "hello\r\n"
		}
		return terminal.Frame{Running: true, Output: []byte(log[r.Offset:]), Accepted: true}, nil
	}
	save := func(state []byte) error { saved = state; return nil }
	m := terminal.NewManager(backend, save)
	if len(m.Tools()) != 6 {
		t.Fatal("expected six tools")
	}
	open := terminalCall(t, m, "open", "a", `{"name":"dev","wait":"none"}`)
	if !strings.Contains(open.Content, "hello") {
		t.Fatal(open)
	}
	terminalAction(t, m, "user", `{"op":"send","window":"dev","keys":["date","Enter","C-c","Up"],"requestId":"user","wait":"none"}`)
	if log != "hello\r\ndate\r\x03\x1b[A" {
		t.Fatalf("keys: %q", log)
	}
	terminalCall(t, m, "capture", "b", `{"window":1}`)
	read := terminalCall(t, m, "read", "c", `{"window":"dev","match":"(?i)DATE","timeout":0.1}`)
	if !strings.Contains(read.Content, "date") || strings.Contains(read.Content, "hello") || !strings.Contains(read.Content, `"waited":"match"`) {
		t.Fatalf("shared cursor: %s", read.Content)
	}
	input := `{"window":1,"keys":["hi"],"wait":"exit","timeout":0.01}`
	first := terminalCall(t, m, "send", "d", input)
	if !strings.Contains(first.Content, `"waited":"timeout"`) {
		t.Fatal(first)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = terminal.NewManager(backend, save)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if next := terminalCall(t, m, "send", "d", input); next.Content != first.Content || sends != 2 {
		t.Fatalf("input replay: %s, %d", next.Content, sends)
	}
	if _, err := m.Action(t.Context(), "viewer", true, []byte(`{"op":"send","window":1,"keys":["hi"]}`)); !errors.Is(err, errs.ErrForbidden) && !errs.IsCode(err, errs.CodeForbidden) {
		t.Fatal(err)
	}
	if _, err := m.Action(t.Context(), "viewer", false, []byte(`{"op":"read","window":1,"match":"["}`)); err == nil {
		t.Fatal("bad regexp")
	}
	if !strings.Contains(terminalCall(t, m, "list", "e", "{}").Content, "dev") {
		t.Fatal("lost window")
	}
	terminalCall(t, m, "close", "f", `{"window":1}`)
}

func TestTerminalRename(t *testing.T) {
	var calls int
	backend := func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		calls++
		return terminal.Frame{Running: true, Output: []byte("ready"[r.Offset:])}, nil
	}
	var saved []byte
	var directory map[string]terminal.Listing
	var saveErr error
	save := func(data []byte, windows map[string]terminal.Listing) error {
		if saveErr == nil {
			saved, directory = data, windows
		}
		return saveErr
	}
	m := terminal.NewHostedManager(backend, save)
	first := terminalAction(t, m, "owner", `{"op":"open","wait":"none"}`)
	second := terminalAction(t, m, "owner", `{"op":"open","name":"logs","wait":"none"}`)
	rename := `{"op":"rename","window":"` + first.Terminal + `","name":"  开发 shell  ","requestId":"set"}`
	if _, err := m.Action(t.Context(), "viewer", true, []byte(rename)); !errs.IsCode(err, errs.CodeForbidden) {
		t.Fatalf("read-only rename: %v", err)
	}
	renamed := terminalAction(t, m, "viewer", rename)
	if renamed.Name != "开发 shell" || renamed.Terminal != first.Terminal || renamed.Window != first.Window || !renamed.Running ||
		renamed.Control != "following" || renamed.Output != "" || !renamed.Unread || renamed.NextOffset != 0 || calls != 2 || directory[first.Terminal].Name != renamed.Name {
		t.Fatalf("renamed: %+v, backend calls: %d, directory: %v", renamed, calls, directory)
	}
	for _, name := range []string{"logs", second.Terminal} {
		if _, err := m.Action(t.Context(), "viewer", false, []byte(`{"op":"rename","window":1,"name":"`+name+`"}`)); !errors.Is(err, terminal.ErrNameExists) {
			t.Fatalf("duplicate name %q: %v", name, err)
		}
	}
	if got := terminalAction(t, m, "viewer", `{"op":"read","window":"开发 shell"}`); got.Output != "ready" || got.Control != "following" {
		t.Fatalf("reader state lost: %+v", got)
	}
	m = terminal.NewHostedManager(backend, save)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	clearName := `{"op":"rename","window":"开发 shell","name":"  ","requestId":"clear"}`
	saveErr = errors.New("checkpoint failed")
	if _, err := m.Action(t.Context(), "viewer", false, []byte(clearName)); !errors.Is(err, saveErr) {
		t.Fatal(err)
	}
	saveErr = nil
	if got := terminalAction(t, m, "viewer", `{"op":"read","window":1}`); got.Name != renamed.Name {
		t.Fatalf("rename survived failed checkpoint: %+v", got)
	}
	if got := terminalAction(t, m, "viewer", clearName); got.Name != "" || got.Window != first.Window || directory[first.Terminal].Name != "" {
		t.Fatalf("clear name: %+v", got)
	}
	if replay := terminalAction(t, m, "viewer", rename); replay != renamed {
		t.Fatalf("replay: %+v", replay)
	}
	if got := terminalAction(t, m, "viewer", `{"op":"read","window":1}`); got.Name != "" {
		t.Fatalf("replay changed name: %+v", got)
	}
}

func TestTerminalNativeReattach(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	root := t.TempDir()
	var saved []byte
	save := func(data []byte) error { saved = data; return nil }
	m := terminal.NewManager(terminal.Local(root), save)
	t.Cleanup(func() { _ = m.Destroy(context.Background()) })
	first := terminalAction(t, m, "one", `{"op":"open","name":"shell","command":"echo $$ > pid; export V=clara; printf '%s%s\\n' re ady","match":"ready","timeout":3}`)
	if !first.Running || first.Waited != "match" {
		t.Fatalf("open: %+v", first)
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if first.ForegroundUnknown {
			t.Fatalf("unknown job at shell prompt: %+v", first)
		}
		job := terminalAction(t, m, "one", `{"op":"send","window":1,"keys":["sleep 15","Enter"]}`)
		if job.Foreground != "sleep" {
			t.Fatalf("foreground job: %+v", job)
		}
		terminalAction(t, m, "one", `{"op":"send","window":1,"keys":["C-c"]}`)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = terminal.NewManager(terminal.Local(root), save)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	terminalAction(t, m, "one", `{"op":"resize","window":1,"rows":30,"cols":90}`)
	after := terminalAction(t, m, "one", `{"op":"send","window":1,"keys":["test $$ = $(cat pid) && echo $V && stty size","Enter"],"match":"30 90","timeout":3}`)
	if first.Terminal != after.Terminal || !strings.Contains(after.Output, "clara") || after.Waited != "match" {
		t.Fatalf("resume: %+v", after)
	}
	if _, err := m.Action(t.Context(), "other", false, []byte(`{"op":"resize","window":1,"rows":20,"cols":50}`)); err == nil {
		t.Fatal("other viewer stole dimensions")
	}
	terminalAction(t, m, "other", `{"op":"send","window":1,"keys":["echo takeover","Enter"],"wait":"none"}`)
	terminalAction(t, m, "other", `{"op":"resize","window":1,"rows":20,"cols":50}`)
	exited := terminalAction(t, m, "one", `{"op":"send","window":1,"keys":["exit 7","Enter"],"wait":"exit","timeout":3}`)
	if exited.Running || exited.ExitCode == nil || *exited.ExitCode != 7 {
		t.Fatalf("exit: %+v", exited)
	}
	restarted := terminalAction(t, m, "one", `{"op":"restart","window":1}`)
	if !restarted.Running || restarted.Terminal == first.Terminal {
		t.Fatalf("restart: %+v", restarted)
	}
}

func TestTerminalSSHReattach(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil || runtime.GOOS == "windows" {
		t.Skip("requires SSH host with POSIX Python 3")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	backend := func(ctx context.Context, r terminal.Request) (terminal.Frame, error) {
		config := sshtest.Server(t, func(channel ssh.Channel, requests <-chan *ssh.Request) {
			defer channel.Close()
			req := <-requests
			var payload struct{ Command string }
			if req == nil || ssh.Unmarshal(req.Payload, &payload) != nil {
				return
			}
			_ = req.Reply(true, nil)
			body, _ := bufio.NewReader(channel).ReadString('\n')
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", payload.Command)
			cmd.Stdin = strings.NewReader(body)
			cmd.Stdout = channel
			cmd.Stderr = channel.Stderr()
			var status uint32
			if err := cmd.Run(); err != nil {
				status = 1
			}
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		})
		s, err := shell.NewSSH(config)
		if err != nil {
			return terminal.Frame{}, err
		}
		r.Cwd = root
		return terminal.Remote(ctx, s, r)
	}
	m := terminal.NewManager(backend, nil)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
		defer cancel()
		_ = m.Destroy(ctx)
	})
	first := terminalAction(t, m, "user", `{"op":"open","command":"echo $$ > pid; export TESTVAL=survived","wait":"quiet","timeout":5}`)
	next := terminalAction(t, m, "user", `{"op":"send","window":1,"keys":["test $$ = $(cat pid) && echo $TESTVAL","Enter"],"match":"survived","timeout":4}`)
	if first.Terminal != next.Terminal || next.Waited != "match" {
		t.Fatalf("SSH terminal: %+v; %+v", first, next)
	}
	exited := terminalAction(t, m, "user", `{"op":"send","window":1,"keys":["exit 9","Enter"],"wait":"exit","timeout":5}`)
	if exited.Running || exited.Waited != "exit" || exited.ExitCode == nil || *exited.ExitCode != 9 {
		t.Fatalf("SSH exit status: %+v", exited)
	}
	terminalAction(t, m, "user", `{"op":"close","window":1}`)
}

func TestTerminalPendingInputResumesOnce(t *testing.T) {
	var saved []byte
	save := func(state []byte) error { saved = state; return nil }
	var sends int
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var acknowledge bool
	backend := func(ctx context.Context, r terminal.Request) (terminal.Frame, error) {
		frame := terminal.Frame{Running: true}
		switch r.Op {
		case "send":
			sends++
			cancel()
			return frame, ctx.Err()
		case "read":
			frame.Accepted = acknowledge
			if frame.Accepted {
				frame.Output = []byte("ready")
			}
		}
		return frame, nil
	}
	m := terminal.NewManager(backend, save)
	terminalAction(t, m, "user", `{"op":"open","wait":"none"}`)
	request := []byte(`{"op":"send","window":1,"text":"go\r","requestId":"a","match":"ready"}`)
	if _, err := m.Action(ctx, "user", false, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("send did not cancel: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = terminal.NewManager(backend, save)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Action(t.Context(), "user", false, request); !errors.Is(err, codemode.ErrUncertain) {
		t.Fatalf("unacknowledged send: %v", err)
	}
	acknowledge = true
	if got := terminalAction(t, m, "user", string(request)); got.Waited != "match" || got.Output != "ready" || sends != 1 {
		t.Fatalf("send was not reconciled: %+v, sends %d", got, sends)
	}
}

func TestTerminalScreenAndSupplementaryRead(t *testing.T) {
	log := strings.Repeat("é", 16385)
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		return terminal.Frame{Running: true, Accepted: true, Output: []byte(log[r.Offset:])}, nil
	}, nil)
	read := func(op, key, input string) windowResult {
		t.Helper()
		var out windowResult
		err := json.Unmarshal([]byte(terminalCall(t, m, op, key, input).Content), &out)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := read("open", "open", `{"wait":"none"}`)
	if first.Skipped != 1 || first.NextOffset != int64(len(log)) {
		t.Fatal(first.Skipped, first.NextOffset)
	}
	all := read("read", "all", `{"window":1,"offset":0}`)
	if all.Skipped != 0 || all.Output != log {
		t.Fatal("offset did not recover the whole range")
	}
	log += "\x1b[?1049h\x1b[2J\x1b[HVisible\x1b[3;1Hthird"
	screen := read("read", "alt", `{"window":1}`)
	if !screen.Screen || !strings.Contains(screen.Output, "Visible\n\nthird") {
		t.Fatalf("screen: %#v", screen)
	}
}

func TestTerminalReadWhileOtherAgentAdvancesCursor(t *testing.T) {
	started := make(chan struct{}, 1)
	log := ""
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		switch r.Op {
		case "send":
			log += r.Input
		case "read":
			select {
			case started <- struct{}{}:
			default:
			}
		}
		return terminal.Frame{Running: true, Output: []byte(log[r.Offset:])}, nil
	}, nil)
	terminalAction(t, m, "person", `{"op":"open","wait":"none"}`)
	terminalAction(t, m, "person", `{"op":"send","window":1,"text":"before","wait":"none"}`)
	for _, item := range m.Tools() {
		if !strings.HasSuffix(item.Info().Name, "__read") {
			continue
		}
		result := make(chan string, 1)
		go func() {
			value, err := item.Run(t.Context(), model.ToolCall{ID: "first", Input: `{"window":1,"match":"after","timeout":2}`})
			if err != nil {
				result <- err.Error()
				return
			}
			result <- value.Content
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("read not started")
		}
		if second := terminalCall(t, m, "read", "second", `{"window":1}`); !strings.Contains(second.Content, "before") {
			t.Fatal(second)
		}
		terminalAction(t, m, "person", `{"op":"send","window":1,"text":" after","wait":"none"}`)
		if first := <-result; !strings.Contains(first, "before after") {
			t.Fatalf("lost original read position: %s", first)
		}
		return
	}
	t.Fatal("missing read tool")
}

func TestTerminalCloseDuringWait(t *testing.T) {
	started := make(chan struct{}, 1)
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "read" {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		return terminal.Frame{Running: true}, nil
	}, nil)
	terminalAction(t, m, "u", `{"op":"open","wait":"none"}`)
	done := make(chan string, 1)
	go func() {
		body, err := m.Action(t.Context(), "u", false, []byte(`{"op":"read","window":1,"wait":"exit","timeout":2}`))
		if err != nil {
			done <- err.Error()
			return
		}
		done <- string(body)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("read not started")
	}
	terminalCall(t, m, "close", "end", `{"window":1}`)
	if out := <-done; !strings.Contains(out, `"waited":"closed"`) || !strings.Contains(out, `"running":false`) {
		t.Fatal(out)
	}
}

func TestTerminalPlainTextAndModifiedKeys(t *testing.T) {
	var sent terminal.Request
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		frame := terminal.Frame{Running: true}
		if r.Op == "open" {
			frame.Cwd = "ssh://builder/home/user"
			frame.Output = []byte("working 20%\rdone\x1b[K  \r\nabc\bx\x1b[31m!\x1b[0m\r\n$ ")
		}
		if r.Op == "send" {
			sent = r
		}
		return frame, nil
	}, nil)
	for _, item := range m.Tools() {
		if !json.Valid(item.Info().OutputSchema) {
			t.Fatalf("missing %s output schema", item.Info().Name)
		}
	}
	var answer windowResult
	open := terminalCall(t, m, "open", "begin", `{"wait":"none"}`)
	if err := json.Unmarshal([]byte(open.Content), &answer); err != nil || answer.Output != "done\nabx!\n$ " || answer.Rows != 40 || answer.Cols != 120 {
		t.Fatalf("read: %v, %s", err, open.Content)
	}
	list := terminalCall(t, m, "list", "all", `{}`)
	if !strings.Contains(list.Content, `"location":{"machine":"ssh://builder","folder":"/home/user"}`) || strings.Contains(list.Content, "foregroundUnknown") {
		t.Fatal(list.Content)
	}
	terminalCall(t, m, "send", "send", `{"window":1,"keys":["C-Left","M-F1","S-Tab","Escape","x","C-?"],"wait":"none"}`)
	if sent.Input != "\x1b[1;5D\x1b[1;3P\x1b[Z\x1bx\x7f" || len(sent.Pauses) != 1 || sent.Pauses[0] != len(sent.Input)-2 {
		t.Fatalf("sent %q with pauses %v", sent.Input, sent.Pauses)
	}
}

func TestTerminalOfflineAndPermissionDenied(t *testing.T) {
	var failure error
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		frame := terminal.Frame{Running: true}
		if r.Op == "open" {
			frame.Output = []byte("connected")
		}
		return frame, failure
	}, nil)
	terminalAction(t, m, "u", `{"op":"open","wait":"none"}`)
	failure = errors.New("offline")
	if out := terminalAction(t, m, "viewer", `{"op":"read","window":1}`); out.Status != "reconnecting" || out.Output != "connected" {
		t.Fatal(out)
	}
	failure = errs.ErrForbidden
	if out, err := m.Action(t.Context(), "viewer", true, []byte(`{"op":"capture","window":1}`)); !errors.Is(err, errs.ErrForbidden) || len(out) > 0 {
		t.Fatalf("unauthorized capture %s: %v", out, err)
	}
	failure = nil
	if out := terminalAction(t, m, "viewer", `{"op":"read","window":1}`); out.Status != "running" || out.Output != "" {
		t.Fatal(out)
	}
}

func TestTerminalFollowTakeoverAndCheckedClose(t *testing.T) {
	foreground := ""
	unknown := false
	closed := false
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "close" {
			closed = true
		}
		return terminal.Frame{Running: true, Foreground: foreground, ForegroundUnknown: unknown}, nil
	}, nil)
	action := func(actor, input, want string) {
		t.Helper()
		got, err := m.Action(t.Context(), actor, false, []byte(input))
		if err != nil || !strings.Contains(string(got), want) {
			t.Fatalf("%s: %s, %v", input, got, err)
		}
	}
	action("first", `{"op":"open","wait":"none","rows":15,"cols":65}`, `"control":"driving"`)
	action("second", `{"op":"resize","window":1,"cols":90,"rows":20,"follow":true}`, `"cols":65`)
	action("second", `{"op":"send","window":1,"cols":90,"rows":20,"text":"x","wait":"none"}`, `"control":"driving"`)
	action("first", `{"op":"read","window":1}`, `"control":"following"`)
	action("second", `{"op":"release","window":1}`, `{}`)
	action("first", `{"op":"read","window":1}`, `"control":"available"`)
	foreground = "sleep"
	action("first", `{"op":"close","window":1,"ifIdle":true,"requestId":"close1"}`, `"foreground":"sleep"`)
	foreground, unknown = "", true
	action("first", `{"op":"close","window":1,"ifIdle":true}`, `"foregroundUnknown":true`)
	unknown = false
	action("first", `{"op":"close","window":1,"ifIdle":true,"requestId":"close1"}`, `"busy":true`)
	if closed {
		t.Fatal("terminated busy job")
	}
	action("first", `{"op":"close","window":1,"ifIdle":true}`, `"window":1`)
	if !closed {
		t.Fatal("did not close an idle window")
	}
}

func TestTerminalViewerReadsExcludeBackgroundPolling(t *testing.T) {
	var active, background int
	m := terminal.NewManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "read" {
			if r.Background {
				background++
			} else {
				active++
			}
		}
		return terminal.Frame{Running: true, Accepted: true}, nil
	}, nil)
	defer m.Close()
	terminalAction(t, m, "tab", `{"op":"open","wait":"none"}`)
	terminalAction(t, m, "tab", `{"op":"list"}`)
	terminalCall(t, m, "read", "poll", `{"window":1,"wait":"none"}`)
	terminalAction(t, m, "tab", `{"op":"read","window":1,"wait":"none"}`)
	if active != 1 || background != 2 {
		t.Fatalf("viewer reads %d, background reads %d", active, background)
	}
}

func TestHostedCloseCheckpointAndReplay(t *testing.T) {
	target := terminal.SSHTarget{Fingerprint: "original-key", Username: "owner"}
	var saved []byte
	var fail bool
	var attempts, queued int
	backend := func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		switch r.Op {
		case "open":
			return terminal.Frame{SSHTarget: target, Running: true}, nil
		case "read":
			if !r.Passive || r.AllowPendingClose {
				t.Fatalf("unexpected check: %+v", r)
			}
			return terminal.Frame{}, errors.New("offline")
		case "close":
			if !r.AllowPendingClose || r.SSHTarget != target {
				t.Fatalf("missing original target: %+v", r)
			}
			attempts++
			return terminal.Frame{PendingClose: true}, nil
		}
		t.Fatalf("unexpected operation %s", r.Op)
		return terminal.Frame{}, nil
	}
	saveErr := errors.New("save failed")
	save := func(state []byte, windows map[string]terminal.Listing) error {
		for _, w := range windows {
			if w.Status == "closing" {
				if fail {
					return saveErr
				}
				queued++
			} else if w.Status != "opening" && w.SSHTarget != target {
				t.Fatalf("lost SSH identity: %+v", w)
			}
		}
		saved = state
		return nil
	}
	m := terminal.NewHostedManager(backend, save)
	window := terminalAction(t, m, "user", `{"op":"open","cwd":"ssh://build/work","wait":"none"}`)
	checked, err := m.Action(t.Context(), "user", false, []byte(`{"op":"close","window":1,"ifIdle":true,"requestId":"probe"}`))
	if err != nil || !strings.Contains(string(checked), `"busy":true`) || attempts != 0 {
		t.Fatalf("unchecked close: %s %v", checked, err)
	}
	closeWindow := func() ([]byte, error) {
		return m.Action(t.Context(), "user", false, []byte(`{"op":"close","window":1,"requestId":"confirm"}`))
	}
	fail = true
	stale := []byte(`{"op":"close","window":1,"requestId":"other"}`)
	if _, err = m.Action(t.Context(), "user", false, stale); !errors.Is(err, saveErr) {
		t.Fatal(err)
	}
	if _, err = closeWindow(); !errors.Is(err, saveErr) || m.RunningWindows() != 1 || queued != 0 {
		t.Fatalf("failed close lost window: %v", err)
	}
	fail = false
	reply, err := closeWindow()
	if err != nil || !strings.Contains(string(reply), `"pendingClose":true`) || !strings.Contains(string(reply), window.Terminal) || queued != 1 || m.RunningWindows() != 0 {
		t.Fatalf("missing pending close: %s %v", reply, err)
	}
	m = terminal.NewHostedManager(backend, save)
	if err := m.Restore(saved); err != nil {
		t.Fatal(err)
	}
	replacement := terminalAction(t, m, "user", `{"op":"open","cwd":"ssh://build/work","wait":"none"}`)
	if _, err := m.Action(t.Context(), "user", false, stale); !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("failed request followed a reused window number: %v", err)
	}
	if after, err := closeWindow(); err != nil || string(after) != string(reply) || attempts != 3 || queued != 1 || replacement.Terminal == window.Terminal || m.RunningWindows() != 1 {
		t.Fatalf("replayed close affected replacement: %s %v", after, err)
	}
}

func TestHostedCloseDoesNotQueueRestartOrDestroy(t *testing.T) {
	offline := errors.New("offline")
	backend := func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.AllowPendingClose {
			t.Fatalf("internal close would be retried: %s", r.Op)
		}
		if r.Op == "close" {
			return terminal.Frame{}, offline
		}
		return terminal.Frame{}, nil
	}
	m := terminal.NewHostedManager(backend, func([]byte, map[string]terminal.Listing) error { return nil })
	terminalAction(t, m, "user", `{"op":"open","wait":"none"}`)
	if _, err := m.Action(t.Context(), "user", false, []byte(`{"op":"restart","window":1}`)); !errors.Is(err, offline) {
		t.Fatal(err)
	}
	if err := m.Destroy(t.Context()); !errors.Is(err, offline) {
		t.Fatal(err)
	}
}

func TestHostedMonitorDetectsExitWithoutViewer(t *testing.T) {
	exited := make(chan string, 1)
	m := terminal.NewHostedManager(func(_ context.Context, r terminal.Request) (terminal.Frame, error) {
		if r.Op == "read" && (!r.Background || !r.Passive) {
			t.Error("background observation must not take control of the host")
		}
		return terminal.Frame{Running: r.Op == "open", Accepted: true}, nil
	}, func(_ []byte, windows map[string]terminal.Listing) error {
		for id, w := range windows {
			if w.Status == "exited" {
				select {
				case exited <- id:
				default:
				}
			}
		}
		return nil
	})
	defer m.Close()
	m.MonitorHosted()
	w := terminalAction(t, m, "viewer", `{"op":"open","wait":"none"}`)
	for _, viewer := range []string{"first", "second"} {
		terminalAction(t, m, viewer, `{"op":"list"}`)
	}
	select {
	case id := <-exited:
		if id != w.Terminal || m.RunningWindows() != 0 {
			t.Fatal("wrong window closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("detached shell exit was not observed")
	}
}
