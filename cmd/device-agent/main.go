// Command device-agent provides a tray connection to Clara Cloud.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"clara/internal/deviceagent"
	"clara/internal/filelock"
	"github.com/gogpu/systray"
)

//go:embed icon.png
var icon []byte

func main() {
	if err := run(); err != nil && !errors.Is(err, filelock.ErrBusy) {
		fmt.Fprintln(os.Stderr, "device-agent:", err)
		os.Exit(1)
	}
}

func run() error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	agent, err := deviceagent.Open(filepath.Join(dir, "clara-device-agent"))
	if err != nil {
		return err
	}
	defer agent.Close()
	tray, err := systray.New(&systray.Options{ID: "clara-device-agent"})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	actions := make(chan deviceagent.Action, 1)
	dispatch := func(action deviceagent.Action) func() {
		return func() {
			select {
			case actions <- action:
			default:
			}
		}
	}
	menu := systray.NewMenu()
	status := menu.Add("Clara Device Agent", nil)
	status.SetDisabled(true)
	menu.AddSeparator()
	authorize := menu.Add("授权…", dispatch(deviceagent.Authorize))
	logout := menu.Add("注销", dispatch(deviceagent.Logout))
	logout.SetDisabled(true)
	menu.AddSeparator().Add("退出", stop)
	tray.SetIcon(icon).SetTooltip("Clara Device Agent").SetMenu(menu).Show()

	done := make(chan error, 1)
	launch := func(address string) error { return openBrowser(ctx, address) }
	go func() {
		err := agent.Run(ctx, actions, launch, func(s deviceagent.Status) {
			status.SetLabel(statusLabel(s))
			signedIn := s.State != deviceagent.SignedOut && s.State != deviceagent.Authorizing
			authorize.SetDisabled(signedIn)
			logout.SetDisabled(!signedIn)
			if s.Err != nil {
				fmt.Fprintln(os.Stderr, "device-agent:", s.Err)
			}
		})
		tray.Remove()
		done <- err
	}()
	err = tray.Run()
	stop()
	return errors.Join(err, <-done)
}

func statusLabel(s deviceagent.Status) string {
	labels := [...]string{
		deviceagent.SignedOut: "未授权", deviceagent.Authorizing: "授权中",
		deviceagent.Connecting: "连接中", deviceagent.Connected: "已连接",
		deviceagent.Reconnecting: "重连中", deviceagent.Paused: "已暂停",
	}
	text := labels[s.State]
	if s.Err != nil {
		text = "授权失败"
		if errors.Is(s.Err, context.DeadlineExceeded) {
			text = "授权超时"
		}
	}
	if s.Instance != "" {
		_, host, _ := strings.Cut(s.Instance, "://")
		text += " · " + host
	}
	return text
}

func openBrowser(ctx context.Context, address string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", address)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", address)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", address)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
