//go:build darwin || linux || windows

package cli

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"clara/internal/deviceagent"
	"github.com/gogpu/systray"
)

//go:embed device.png
var deviceIcon []byte

// A launch from Explorer has no terminal to fall back to.
func runDevice(ctx context.Context, home string, stderr io.Writer) error {
	connector, err := deviceagent.Open(home)
	if err != nil {
		return err
	}
	defer connector.Close()

	report := func(s deviceagent.Status) {
		if stderr == nil {
			return
		}
		switch {
		case s.Err != nil:
			fmt.Fprintln(stderr, s.Err)
		case s.URL != "":
			printLoginURL(stderr, s.URL)
		case s.State != deviceagent.SigningIn:
			fmt.Fprintln(stderr, s.State)
		}
	}
	if stderr != nil && (os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || !hasDesktop(ctx)) {
		return connector.Run(ctx, nil, report)
	}
	tray, err := systray.New(&systray.Options{ID: "clara-code"})
	if err != nil {
		if stderr == nil {
			return err
		}
		return connector.Run(ctx, nil, report)
	}

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	menu := newDeviceMenu(stop, func(address string) {
		if err := deviceagent.OpenBrowser(ctx, address); err != nil && ctx.Err() == nil {
			if stderr != nil {
				printLoginURL(stderr, address)
			} else {
				tray.ShowNotification("无法打开登录页", address)
			}
		}
	})
	tray.SetIcon(deviceIcon).SetTooltip("Clara Code").SetMenu(menu.Menu).Show()

	done := make(chan error, 1)
	go func() {
		err := connector.Run(ctx, menu.actions, func(s deviceagent.Status) {
			report(s)
			menu.update(s)
		})
		tray.Remove()
		done <- err
	}()
	err = tray.Run()
	stop()
	return errors.Join(err, <-done)
}

type deviceMenu struct {
	*systray.Menu
	status, account, quit *systray.MenuItem
	actions               chan deviceagent.Action
	open                  func(string)
}

func newDeviceMenu(stop func(), open func(string)) *deviceMenu {
	m := &deviceMenu{Menu: systray.NewMenu(), actions: make(chan deviceagent.Action, 1), open: open}
	m.status = m.Add("Clara Code", nil)
	m.status.SetDisabled(true)
	m.account = m.AddSeparator().Add("登录", nil)
	m.account.SetDisabled(true)
	m.quit = m.AddSeparator().Add("退出", stop)
	return m
}

func (m *deviceMenu) send(action deviceagent.Action) {
	select {
	case m.actions <- action:
	default:
	}
}

func (m *deviceMenu) update(s deviceagent.Status) {
	m.status.SetLabel(deviceStatusLabel(s))
	m.account.SetDisabled(true)
	m.account.SetOnClick(nil)
	switch s.State {
	case deviceagent.SigningIn:
		if s.URL == "" {
			return
		}
		m.account.SetLabel("重新打开登录页")
		m.account.SetOnClick(func() { go m.open(s.URL) })
	case deviceagent.SignedOut:
		m.account.SetLabel("登录")
		m.account.SetOnClick(func() { m.send(deviceagent.SignIn) })
	case deviceagent.Connecting, deviceagent.Connected, deviceagent.Reconnecting, deviceagent.Paused:
		m.account.SetLabel("注销")
		m.account.SetOnClick(func() { m.send(deviceagent.SignOut) })
	default:
		return
	}
	m.account.SetDisabled(false)
}

func deviceStatusLabel(s deviceagent.Status) string {
	label := map[deviceagent.State]string{
		deviceagent.SigningIn: "登录中", deviceagent.SignedOut: "未登录", deviceagent.SigningOut: "正在注销",
		deviceagent.Connecting: "连接中", deviceagent.Connected: "已连接", deviceagent.Paused: "已暂停",
		deviceagent.Reconnecting: "重连中", deviceagent.Disconnected: "已断开",
	}[s.State]
	if s.Err != nil {
		switch {
		case s.Instance != "":
			label = "已在本机注销，远端撤销失败"
		case errors.Is(s.Err, context.DeadlineExceeded):
			label = "登录超时"
		default:
			label = "登录失败"
		}
	}
	if instance, err := url.Parse(s.Instance); err == nil && instance.Host != "" {
		label += " · " + instance.Host
	}
	return label
}
