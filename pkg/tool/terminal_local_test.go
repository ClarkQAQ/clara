package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A transport can observe a deadline before the context's timer runs.
type expiredTerminalDial struct {
	context.Context
	at time.Time
}

func (d expiredTerminalDial) Deadline() (time.Time, bool) { return d.at, true }

func TestTerminalDialDeadlineDoesNotEndWindow(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(name, t.TempDir())
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	local := LocalTerminals(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := NewTerminalManager(func(c context.Context, r TerminalRequest) (TerminalFrame, error) {
		if r.Op == "open" {
			dir, err := terminalFolder(r.ID)
			if err != nil {
				return TerminalFrame{}, err
			}
			if err = os.MkdirAll(dir, 0700); err != nil {
				return TerminalFrame{}, err
			}
			if err = os.WriteFile(filepath.Join(dir, "output"), nil, 0600); err != nil {
				return TerminalFrame{}, err
			}
			return TerminalFrame{Running: true}, (terminalHostRecord{Address: listener.Addr().String()}).save(dir)
		}
		resp, err := local(c, r)
		cancel()
		return resp, err
	}, nil)
	if _, err = m.Action(t.Context(), "tab", false, []byte(`{"op":"open","wait":"none"}`)); err != nil {
		t.Fatal(err)
	}
	_, err = m.Action(expiredTerminalDial{ctx, time.Now().Add(-time.Millisecond)}, "tab", false, []byte(`{"op":"read","window":1,"wait":"exit"}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if m.RunningWindows() != 1 {
		t.Fatal("a dial timeout ended the live window")
	}
	// The same host may lose an individual reply, then answer the next read.
	go func() {
		for i := 0; i < 2; {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var req TerminalRequest
			if json.NewDecoder(conn).Decode(&req) == nil {
				if i == 1 {
					_ = json.NewEncoder(conn).Encode(terminalHostResponse{})
				}
				i++
			}
			_ = conn.Close()
		}
	}()
	for _, want := range []string{"reconnecting", "running", "exited"} {
		if want == "exited" {
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
		}
		data, err := m.Action(t.Context(), "tab", false, []byte(`{"op":"read","window":1}`))
		if err != nil {
			t.Fatal(err)
		}
		var answer terminalAnswer
		if err = json.Unmarshal(data, &answer); err != nil || answer.Running != (want != "exited") || answer.Status != want || answer.ExitCode != nil {
			t.Fatalf("expected %s, got %s, %v", want, data, err)
		}
	}
}
