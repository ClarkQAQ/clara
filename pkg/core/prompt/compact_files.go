package prompt

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Keep the file history independent of the summarizer. A later read does not
// erase a modification, and an unsuccessful edit does not count as a write.
func handoffFiles(history []model.Message) (read, modified []string) {
	reads, writes := make(map[string]bool), make(map[string]bool)
	pending := make(map[string]model.ToolCallPart)
	for _, message := range core.NestedMessages(core.HandoffMessages(history)) {
		if handoffMessage(message) && message.Metadata != nil {
			for _, path := range message.Metadata.ReadFiles {
				reads[path] = true
			}
			for _, path := range message.Metadata.ModifiedFiles {
				writes[path] = true
			}
		}
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				switch call.ToolName {
				case "read", "view", "write", "edit":
					pending[call.ToolCallID] = call
				}
				continue
			}
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || result.ProviderExecuted {
				continue
			}
			call, found := pending[result.ToolCallID]
			delete(pending, result.ToolCallID)
			if !found || result.Output == nil || result.Output.GetType() == model.ToolResultContentTypeError {
				continue
			}
			var args struct{ Path string }
			if json.Unmarshal([]byte(call.Input), &args) != nil || args.Path == "" {
				continue
			}
			if call.ToolName == "write" || call.ToolName == "edit" {
				writes[args.Path] = true
			} else {
				reads[args.Path] = true
			}
		}
	}
	for path := range writes {
		delete(reads, path)
	}
	return slices.Sorted(maps.Keys(reads)), slices.Sorted(maps.Keys(writes))
}

func handoffFileList(read, modified []string) (full, brief string) {
	if len(read)+len(modified) == 0 {
		return "", ""
	}
	var out strings.Builder
	section := func(name string, paths []string) {
		if len(paths) == 0 {
			return
		}
		fmt.Fprintf(&out, "\n\n<%s>\n", name)
		for _, path := range paths {
			if strings.ContainsAny(path, "\r\n<>") {
				escaped, _ := json.Marshal(path)
				path = string(escaped)
			}
			out.WriteString(path)
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "</%s>", name)
	}
	section("read-files", read)
	section("modified-files", modified)
	return out.String(), fmt.Sprintf("\n\n[File paths omitted for space (%d read, %d modified)]", len(read), len(modified))
}

// File lists are rebuilt from durable metadata. Only the checkpoint prose
// needs to pass through another summary model request.
func handoffProse(m model.Message) (model.TextPart, bool) {
	if !handoffMessage(m) || len(m.Content) != 1 {
		return model.TextPart{}, false
	}
	text, ok := model.AsMessagePart[model.TextPart](m.Content[0])
	if ok && m.Metadata != nil {
		list, brief := handoffFileList(m.Metadata.ReadFiles, m.Metadata.ModifiedFiles)
		text.Text = strings.TrimSuffix(strings.TrimSuffix(text.Text, list), brief)
	}
	return text, ok
}
