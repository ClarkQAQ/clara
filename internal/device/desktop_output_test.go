package device

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

func TestDesktopOutputChecksFinalOffset(t *testing.T) {
	for _, size := range []int64{3, 5} {
		r := desktopReply{stream: true, done: make(chan appwire.DesktopResponse, 1)}
		if r.accept(appwire.DesktopResponse{More: true, Data: []byte("abc")}) {
			t.Fatal("accepted an intermediate frame as final")
		}
		if !r.accept(appwire.DesktopResponse{Offset: size}) {
			t.Fatal("missing final response")
		}
		got := <-r.done
		if got.Output != "abc" || (got.Code == "") != (size == 3) {
			t.Fatalf("incorrect completion at %d: %+v", size, got)
		}
	}
}

func TestDesktopOutputMalformedFrames(t *testing.T) {
	for _, frame := range []appwire.DesktopResponse{
		{Offset: 3, More: true, Code: "invalid", Data: []byte("more")},
		{Offset: 3, More: true, Data: []byte("more"), Error: "interrupted"},
		{Offset: 3, Error: "missing status"},
		{Offset: 3, More: true},
		{Offset: 3, More: true, Data: []byte("more"), Output: "mixed output"},
		{Offset: 3, Output: "silent legacy fallback"},
		{Offset: 3, Data: []byte("missed data")},
	} {
		r := desktopReply{stream: true, done: make(chan appwire.DesktopResponse, 1), output: []byte("abc")}
		if !r.accept(frame) {
			t.Fatal("malformed frame did not terminate the request")
		}
		got := <-r.done
		if got.Code == "" || got.Output != "abc" || !r.incomplete || (r.interrupted != nil) != frame.More {
			t.Fatalf("malformed outcome %+v: %+v", got, r)
		}
	}
}

func TestDesktopCommandRequiresChunkedOutput(t *testing.T) {
	ctx, monitor := MonitorDesktops(t.Context(), &DesktopIdentity{ID: "device", Session: "login"})
	link := &desktopLink{ctx: ctx, enabled: true, session: "login", verify: func(context.Context) error { return nil }}
	var service Service
	service.desktops.links = map[desktopKey]*desktopLink{{"account", "device"}: link}
	var intents int
	monitor.OnMutation = func(context.Context, bool) error {
		intents++
		return errors.New("unexpected command dispatch")
	}
	_, err := service.DesktopCommand(ctx, "account", "device", tool.Spec{Command: "echo ran"})
	if !errs.IsCode(err, errs.CodeUnsupported) || !strings.Contains(err.Error(), "Clara Code") || intents != 0 || link.sequence != 0 || monitor.Failure().Reason != "" {
		t.Fatalf("incompatible command: intents=%d, requests=%d, failure=%+v, err=%v", intents, link.sequence, monitor.Failure(), err)
	}
}

func TestDesktopTerminalNegotiation(t *testing.T) {
	link := &desktopLink{ctx: t.Context(), enabled: true, session: "login", hello: appwire.DesktopHello{OutputChunks: true}}
	var service Service
	service.desktops.links = map[desktopKey]*desktopLink{{"one", "dev"}: link}
	_, err := service.DesktopTerminal(t.Context(), "one", "dev", tool.TerminalRequest{Op: "open"})
	if !errs.IsCode(err, errs.CodeUnsupported) || link.sequence != 0 {
		t.Fatalf("legacy connection received terminal request: %v", err)
	}
}
