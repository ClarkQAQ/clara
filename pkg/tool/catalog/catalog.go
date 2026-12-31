// Package catalog defines the built-in tool surface independently of either host.
package catalog

import "strings"

const SubagentPrefix = "clara__subagent__"

type Exposure uint8

const (
	Unknown Exposure = iota
	Direct
	Shared
	Script
)

func Mode(name string) Exposure {
	switch name {
	case "read", "view", "write", "edit", "shell":
		return Shared
	case "codemode", "handoff":
		return Direct
	}
	if _, ok := scripts[name]; ok {
		return Script
	}
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if service, action, ok := strings.Cut(rest, "__"); ok && service != "" && action != "" {
			return Script
		}
	}
	return Unknown
}

func Group(name string) string {
	switch name {
	case "codemode":
		return "codemode"
	case "handoff":
		return "context"
	}
	switch Mode(name) {
	case Shared:
		return "coding"
	case Script:
		if strings.HasPrefix(name, "mcp__") {
			return "mcp"
		}
		group, _, _ := strings.Cut(strings.TrimPrefix(name, "clara__"), "__")
		return group
	}
	return "custom"
}
