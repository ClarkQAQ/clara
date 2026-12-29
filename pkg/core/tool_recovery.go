package core

import (
	"encoding/json"

	"clara/pkg/model"
	"clara/pkg/tool/catalog"
)

// RetiredTool checks only unfinished product turns. SDK hosts can register
// arbitrary tools, so the generic runtime does not enforce the Clara catalog.
func RetiredTool(staged []model.Message, script json.RawMessage) string {
	for _, message := range staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if ok && !call.ProviderExecuted && catalog.Mode(call.ToolName) == catalog.Unknown {
				return call.ToolName
			}
		}
	}
	if len(script) == 0 {
		return ""
	}
	// Only issued calls matter. A saved catalog may include retired entries
	// that the script never invoked.
	var journal struct {
		Journal struct {
			Calls []struct{ Name string }
		}
	}
	if json.Unmarshal(script, &journal) == nil {
		for _, call := range journal.Journal.Calls {
			if catalog.Mode(call.Name) == catalog.Unknown {
				return call.Name
			}
		}
	}
	return ""
}
