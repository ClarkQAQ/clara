package terminal

import (
	"context"
	"errors"
	"strings"

	"clara/internal/deviceagent"
)

func (a *app) openSetup() {
	a.picker = &picker{kind: "setup", title: "Welcome to Clara Code", startup: true, items: []choice{
		{id: "cloud", label: "Sign in with Clara Cloud"},
		{id: "local", label: "Configure a model provider"},
	}}
}

func (a *app) cloudCommand(command, arg string) {
	if command == "/logout" && arg != "" {
		a.notice(errors.New("usage: /logout"))
		return
	}
	if command == "/login" && strings.ContainsAny(arg, " \t\n") {
		a.notice(errors.New("usage: /login [INSTANCE]"))
		return
	}
	home, conv := a.host.Config.Home, a.conv
	label := "Refreshing Cloud models"
	switch command {
	case "/login":
		label = "Signing in to Clara Cloud"
	case "/logout":
		label = "Signing out of Clara Cloud"
	}
	links := make(chan string, 1)
	a.loginLink = links
	a.operation(label, func(ctx context.Context) operationResult {
		result := operationResult{cloudCommand: command, draft: arg}
		switch command {
		case "/login":
			login, err := deviceagent.Login(ctx, home, arg, func(address string) { links <- address })
			if err != nil {
				result.err = err
				return result
			}
			result.label = "Signed in to " + login.Instance
		case "/logout":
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
	if result.label != "" && (result.cloudCommand != "/login" || c.CloudLoggedIn() || c.Options.SkipCloud) {
		a.view.message("notice", result.label)
	}
	if c.CloudError != nil && result.cloudCommand != "/logout" {
		a.notice(c.CloudError)
	}
	if result.cloudCommand == "/model" {
		a.modelPicker(result.draft)
	} else if result.cloudCommand == "/login" && a.modelMissing() {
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
