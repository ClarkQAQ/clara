package device

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"clara/pkg/appwire"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
)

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
	_, err := service.DesktopCommand(ctx, "account", "device", shell.Spec{Command: "echo ran"})
	if !errs.IsCode(err, errs.CodeUnsupported) || !strings.Contains(err.Error(), "Clara Code") || intents != 0 || link.sequence != 0 || monitor.Failure().Reason != "" {
		t.Fatalf("incompatible command: intents=%d, requests=%d, failure=%+v, err=%v", intents, link.sequence, monitor.Failure(), err)
	}
}

func TestDesktopTerminalNegotiation(t *testing.T) {
	link := &desktopLink{ctx: t.Context(), enabled: true, session: "login", hello: appwire.DesktopHello{OutputChunks: true}}
	var service Service
	service.desktops.links = map[desktopKey]*desktopLink{{"one", "dev"}: link}
	_, err := service.DesktopTerminal(t.Context(), "one", "dev", terminal.Request{Op: "open"})
	if !errs.IsCode(err, errs.CodeUnsupported) || link.sequence != 0 {
		t.Fatalf("legacy connection received terminal request: %v", err)
	}
}

func TestDesktopPingReadsCurrentTimeout(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := runtimesettings.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		link := desktopLink{ctx: ctx, cancel: cancel, settings: settings}
		values := settings.Current()
		values.Revision++
		values.Overrides.HTTPTimeout = 47 * time.Second
		settings.PublishCommitted(values)
		link.verify = func(request context.Context) error {
			deadline, ok := request.Deadline()
			if !ok || time.Until(deadline) != values.Overrides.HTTPTimeout {
				t.Fatalf("ping deadline = %v", deadline)
			}
			return errors.New("stop")
		}
		link.monitor()
	})
}
