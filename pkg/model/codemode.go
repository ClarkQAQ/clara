package model

import (
	"net/url"
	"strconv"
	"strings"
)

// SupportsCodeModeSource identifies Responses models that accept raw JavaScript.
// Deployment aliases without a recognisable model family keep the JSON schema.
func SupportsCodeModeSource(model, endpoint string) bool {
	if parsed, err := url.Parse(endpoint); err == nil && strings.EqualFold(parsed.Hostname(), "openrouter.ai") {
		return false
	}
	name := strings.ToLower(model)
	name = strings.TrimPrefix(name, "openai/")
	version, ok := strings.CutPrefix(name, "gpt-")
	if !ok {
		return false
	}
	end := 0
	for end < len(version) && version[end] >= '0' && version[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(version[:end])
	return err == nil && n >= 5
}
