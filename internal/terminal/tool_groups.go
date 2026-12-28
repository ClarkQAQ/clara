package terminal

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"clara/pkg/appwire"
)

func (a *app) toolGroups(arg string) {
	var change *appwire.ToolGroupChange
	if fields := strings.Fields(arg); len(fields) != 0 {
		if len(fields) != 3 || (fields[0] != "global" && fields[0] != "session") || (fields[2] != "on" && fields[2] != "off" && (fields[0] != "session" || fields[2] != "inherit")) {
			a.notice(errors.New("usage: /tools global GROUP on|off or /tools session GROUP on|off|inherit"))
			return
		}
		change = &appwire.ToolGroupChange{Scope: fields[0], Name: fields[1]}
		if fields[2] != "inherit" {
			change.Enabled = new(fields[2] == "on")
		}
	}
	view, err := a.conv.ToolGroups(a.ctx, change)
	if err != nil {
		a.notice(err)
		return
	}
	state := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	lines := []string{fmt.Sprintf("%-15s %-8s %-8s %s", "Group", "Global", "Session", "Effective")}
	for _, name := range slices.Sorted(maps.Keys(view.Global)) {
		choice := "inherit"
		if value, ok := view.Session[name]; ok {
			choice = state(value)
		}
		lines = append(lines, fmt.Sprintf("%-15s %-8s %-8s %s", name, state(view.Global[name]), choice, state(view.Effective[name])))
	}
	a.report("Tool groups", "", lines)
}
