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

var scripts = map[string]struct{}{
	"clara__model__list":                {},
	"clara__context__list":              {},
	"clara__context__read":              {},
	"clara__context__compress":          {},
	"clara__context__fold":              {},
	"clara__question__ask":              {},
	"clara__question__ask_async":        {},
	"clara__plan__get":                  {},
	"clara__plan__update":               {},
	"clara__session__list":              {},
	"clara__session__make":              {},
	"clara__session__config":            {},
	"clara__session__configure":         {},
	"clara__session__send":              {},
	"clara__session__answer":            {},
	"clara__session__queue":             {},
	"clara__session__stop":              {},
	"clara__session__archive":           {},
	"clara__session__remove":            {},
	SubagentPrefix + "list":             {},
	SubagentPrefix + "spawn":            {},
	SubagentPrefix + "config":           {},
	SubagentPrefix + "configure":        {},
	SubagentPrefix + "send":             {},
	SubagentPrefix + "answer":           {},
	SubagentPrefix + "wait":             {},
	SubagentPrefix + "stop":             {},
	SubagentPrefix + "close":            {},
	"clara__project__list":              {},
	"clara__project__make":              {},
	"clara__project__configure":         {},
	"clara__project__move":              {},
	"clara__project__reorder":           {},
	"clara__project__remove":            {},
	"clara__settings__config":           {},
	"clara__settings__configure":        {},
	"clara__billing__read":              {},
	"clara__billing__list_requests":     {},
	"clara__source__list":               {},
	"clara__library__list":              {},
	"clara__library__search":            {},
	"clara__library__stat":              {},
	"clara__library__mkdir":             {},
	"clara__library__copy":              {},
	"clara__library__move":              {},
	"clara__library__remove":            {},
	"clara__library__list_trash":        {},
	"clara__library__restore_trash":     {},
	"clara__transfer__copy":             {},
	"clara__transfer__move":             {},
	"clara__terminal__list":             {},
	"clara__terminal__open":             {},
	"clara__terminal__send":             {},
	"clara__terminal__read":             {},
	"clara__terminal__capture":          {},
	"clara__terminal__close":            {},
	"clara__web__search":                {},
	"clara__web__fetch":                 {},
	"clara__document__ocr":              {},
	"clara__image__generate":            {},
	"clara__speech__recognize":          {},
	"clara__speech__generate":           {},
	"clara__reminder__list":             {},
	"clara__reminder__read":             {},
	"clara__reminder__make":             {},
	"clara__reminder__configure":        {},
	"clara__reminder__set_completed":    {},
	"clara__reminder__remove":           {},
	"clara__automation__list":           {},
	"clara__automation__make":           {},
	"clara__automation__config":         {},
	"clara__automation__configure":      {},
	"clara__automation__run":            {},
	"clara__automation__runs":           {},
	"clara__automation__remove":         {},
	"clara__inbox__list":                {},
	"clara__inbox__read":                {},
	"clara__outbox__list":               {},
	"clara__outbox__read":               {},
	"clara__channel__list":              {},
	"clara__message__send":              {},
	"clara__message__react":             {},
	"clara__message__skip_reply":        {},
	"clara__face__set_expression":       {},
	"clara__tick__manage_subscriptions": {},
	"clara__tick__report":               {},
	"clara__runtime__sleep":             {},
	"clara__verification__report":       {},
}
