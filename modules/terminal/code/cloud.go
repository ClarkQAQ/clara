package terminal

import (
	"context"
	"errors"
	"strings"

	"clara/internal/selected/devices/code"
	"clara/internal/selected/devices/code/loginui"
	"clara/pkg/tui"
)

func (a *app) openSetup() {
	a.picker = &picker{kind: "setup", title: "Welcome to Clara Code", startup: true, items: []choice{
		{id: "cloud", label: "Sign in with Clara Cloud"},
		{id: "local", label: "Configure a model provider"},
	}}
}

func (a *app) cloudCommand(command, arg string) {
	if command == "/cloud login" && strings.ContainsAny(arg, " \t\n") {
		a.notice(errors.New("usage: /cloud login [INSTANCE]"))
		return
	}
	if command == "/cloud login" {
		current, err := deviceagent.ReadSession(a.host.Config.Home)
		if err != nil {
			a.notice(err)
			if a.conv == nil {
				a.openSetup()
			}
			return
		}
		if arg == "" {
			arg = current.Instance
		}
		a.loginForm = loginui.New(arg, deviceagent.RecommendedMethod())
		return
	}
	a.startCloudCommand(command, arg, "")
}

func (a *app) handleLogin(input tui.Key) {
	f := a.loginForm
	done, err := f.Key(a.bindKey(input))
	if err != nil {
		a.loginForm = nil
		if a.conv == nil {
			a.openSetup()
		}
	} else if done {
		a.loginForm = nil
		a.startCloudCommand("/cloud login", f.Instance, f.Method)
	}
}

func (a *app) startCloudCommand(command, arg, method string) {
	home, conv, timeouts := a.host.Config.Home, a.conv, a.host.Config.Timeouts
	label := "Refreshing Cloud models"
	switch command {
	case "/cloud login":
		label = "Signing in to Clara Cloud"
	case "/cloud logout":
		label = "Signing out of Clara Cloud"
	}
	links := make(chan string, 1)
	a.loginLink = links
	a.operation(label, func(ctx context.Context) operationResult {
		ctx = timeouts.Context(ctx)
		result := operationResult{cloudCommand: command, draft: arg}
		switch command {
		case "/cloud login":
			login, err := deviceagent.Login(ctx, home, deviceagent.LoginOptions{
				Instance: arg, Method: method,
				Show: func(link deviceagent.LoginLink) { links <- link.Message() },
			})
			if err != nil {
				result.err = err
				return result
			}
			result.label = "Signed in to " + login.Instance
		case "/cloud logout":
			result.err = deviceagent.Logout(ctx, home)
			if result.err == nil {
				result.label = "Signed out of Clara Cloud"
			}
		}
		if conv != nil {
			result.err = errors.Join(result.err, conv.RefreshCloud(ctx))
		}
		return result
	})
}

func (a *app) finishCloudCommand(result operationResult) {
	if result.err != nil && !errors.Is(result.err, context.Canceled) {
		a.notice(result.err)
	}
	if a.conv == nil {
		if result.err != nil {
			a.openSetup()
		} else {
			a.startup()
		}
		return
	}
	a.editor.insert(a.operationDraft.text)
	a.operationDraft.replace("")
	a.syncModelConfig()
	if result.err != nil {
		return
	}
	c := a.host.Config
	if result.label != "" && (result.cloudCommand != "/cloud login" || c.CloudLoggedIn() || c.Options.SkipCloud) {
		a.view.message("notice", result.label)
	}
	if c.CloudError != nil && result.cloudCommand != "/cloud logout" {
		a.notice(c.CloudError)
	}
	if result.cloudCommand == "/model" {
		a.modelPicker(result.draft)
	} else if result.cloudCommand == "/cloud login" && a.modelMissing() {
		a.modelPicker("")
	}
}

func (a *app) modelMissing() bool {
	meta := a.conv.Store.Meta()
	_, ok := a.host.Config.Models[meta.Model]
	return meta.Model == "" || !ok
}

func (a *app) syncModelConfig() {
	c := a.conv.CurrentConfig()
	if c.CloudWarning != "" && c.CloudWarning != a.host.Config.CloudWarning {
		a.view.message("warning", c.CloudWarning)
	}
	a.host.Config = c
}
