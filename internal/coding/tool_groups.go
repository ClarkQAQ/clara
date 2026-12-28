package coding

import (
	"context"
	"errors"
	"slices"

	"clara/pkg/appwire"
	"clara/pkg/core"
)

var codeGroups = []string{"codemode", "coding", "context", "instructions", "mcp", "media", "plan", "questions", "review", "runtime", "skills", "subagent", "terminal", "web"}

// ToolGroups also provides the read-only form used by ACP and the TUI.
func (c *Conversation) ToolGroups(ctx context.Context, change *appwire.ToolGroupChange) (appwire.ToolGroupSettings, error) {
	var result appwire.ToolGroupSettings
	if change != nil {
		if !slices.Contains(codeGroups, change.Name) {
			return result, errors.New("unknown tool group")
		}
		switch change.Scope {
		case "global":
			if change.Enabled == nil {
				return result, errors.New("global tool group needs an enabled value")
			}
			if err := c.Host.Config.SetUserToolGroup(ctx, change.Name, *change.Enabled); err != nil {
				return result, err
			}
		case "session":
			if err := c.Store.SetToolGroup(change.Name, change.Enabled); err != nil {
				return result, err
			}
		default:
			return result, errors.New("expected global or session")
		}
	}
	global, err := c.Host.Config.UserToolGroups()
	if err != nil {
		return result, err
	}
	result.Session = c.Store.Meta().ToolGroups
	effective := global.With(result.Session)
	result.Global = make(map[string]bool, len(codeGroups))
	result.Effective = make(map[string]bool, len(codeGroups))
	for _, name := range codeGroups {
		result.Global[name] = global.Enabled(name)
		result.Effective[name] = effective.Enabled(name)
	}
	return result, nil
}

func (c *Conversation) effectiveGroups(role string) (core.ToolGroups, error) {
	global, err := c.Host.Config.UserToolGroups()
	if err != nil {
		return nil, err
	}
	groups := global.With(c.Store.Meta().ToolGroups)
	if role == "verifier" {
		groups["codemode"] = true
	}
	return groups, nil
}
