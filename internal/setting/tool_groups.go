package setting

import (
	"context"
	"maps"
	"slices"
	"strings"

	"clara/pkg/core"
)

// Read the account-independent user file, without project and launch overrides.
func (c Config) UserToolGroups() (core.ToolGroups, error) {
	if c.Home == "" {
		return c.userToolGroups(), nil
	}
	_, user, err := readUserConfig(c.Home)
	if err != nil {
		return nil, err
	}
	return user.userToolGroups(), nil
}

func (c Config) userToolGroups() core.ToolGroups {
	groups := core.ToolGroups{}
	for name := range strings.SplitSeq(c.DisabledToolGroups, ",") {
		if name = strings.TrimSpace(name); name != "" {
			groups[name] = false
		}
	}
	return groups
}

func (c Config) SetUserToolGroup(ctx context.Context, name string, enabled bool) error {
	return editUserConfig(ctx, c.Home, func(user Config, body []byte) ([]byte, error) {
		groups := user.userToolGroups()
		if enabled {
			delete(groups, name)
		} else {
			groups[name] = false
		}
		return updateRootStrings(body, map[string]string{"disabled_tool_groups": strings.Join(slices.Sorted(maps.Keys(groups)), ", ")})
	})
}
