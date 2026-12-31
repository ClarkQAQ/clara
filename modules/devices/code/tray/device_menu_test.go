//go:build darwin || linux || windows

package tray

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"testing"
	"time"

	"clara/internal/selected/devices/code"
)

func TestDeviceMenu(t *testing.T) {
	if _, err := png.Decode(bytes.NewReader(deviceIcon)); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	opened := make(chan string, 1)
	m := newDeviceMenu(stop, func(address string) { opened <- address })
	check := func(state deviceagent.State, action deviceagent.Action) {
		t.Helper()
		m.update(deviceagent.Status{State: state})
		if m.account.IsDisabled() || !m.status.IsDisabled() {
			t.Fatalf("unexpected menu state for %s", state)
		}
		m.account.InvokeClick()
		select {
		case got := <-m.actions:
			if got != action {
				t.Fatalf("action for %s: %v", state, got)
			}
		default:
			t.Fatalf("missing action for %s", state)
		}
	}
	for _, state := range []deviceagent.State{deviceagent.Connecting, deviceagent.Connected, deviceagent.Paused, deviceagent.Reconnecting} {
		check(state, deviceagent.SignOut)
	}
	m.update(deviceagent.Status{State: deviceagent.SigningOut})
	if !m.account.IsDisabled() || ctx.Err() != nil {
		t.Fatal("sign-out should keep the menu open and disable the account action")
	}
	check(deviceagent.SignedOut, deviceagent.SignIn)
	const address = "http://127.0.0.1/fixture"
	m.update(deviceagent.Status{State: deviceagent.SigningIn, LoginLink: deviceagent.LoginLink{URL: address}})
	m.account.InvokeClick()
	select {
	case got := <-opened:
		if got != address {
			t.Fatalf("unexpected sign-in link %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("sign-in link not reopened")
	}
	m.quit.InvokeClick()
	if ctx.Err() == nil || len(m.actions) != 0 {
		t.Fatal("quit must cancel without changing the login")
	}
}

func TestDeviceStatusLabel(t *testing.T) {
	for _, test := range []struct {
		status deviceagent.Status
		want   string
	}{
		{deviceagent.Status{State: deviceagent.Connected, Instance: "https://cloud.test:8080"}, "已连接 · cloud.test:8080"},
		{deviceagent.Status{State: deviceagent.SignedOut}, "未登录"},
		{deviceagent.Status{State: deviceagent.SignedOut, Err: context.DeadlineExceeded}, "登录超时"},
		{deviceagent.Status{State: deviceagent.SignedOut, Instance: "https://cloud.test", Err: errors.New("offline")}, "已在本机注销，远端撤销失败 · cloud.test"},
	} {
		if label := deviceStatusLabel(test.status); label != test.want {
			t.Errorf("status label %q, want %q", label, test.want)
		}
	}
}
