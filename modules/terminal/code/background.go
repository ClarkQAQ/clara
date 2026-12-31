package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tool/terminal"
)

func (a *app) backgroundSummary() string {
	if a.conv == nil || a.conv.TerminalManager == nil {
		return ""
	}
	n := a.conv.TerminalManager.RunningWindows()
	if n == 0 {
		return ""
	}
	plural := ""
	if n != 1 {
		plural = "s"
	}
	return fmt.Sprintf("%d terminal window%s · /terminal to view", n, plural)
}

func (a *app) restoreCommands(resumed bool) {
	if !resumed {
		for _, activity := range a.conv.Store.Commands() {
			a.view.rememberCell(session.Cell{Kind: "tool", Tool: &activity})
		}
	}
}

func stopWindows(ctx context.Context, manager *terminal.Manager) error {
	body, err := manager.Action(ctx, "view/tui", true, []byte(`{"op":"list"}`))
	if err != nil {
		return err
	}
	var state windowUpdate
	if err := json.Unmarshal(body, &state); err != nil {
		return err
	}
	var failures []error
	for _, window := range state.Windows {
		if !window.Running {
			continue
		}
		action, _ := json.Marshal(windowAction{Op: "close", Window: window.Terminal})
		if _, err := manager.Action(ctx, "view/tui", false, action); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
