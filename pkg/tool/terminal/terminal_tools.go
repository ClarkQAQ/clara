package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"clara/pkg/codemode"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

const terminalPrefix = "clara__terminal__"

type terminalDefinition struct {
	op, description, required, optional string
	effect                              tool.Effect
}

var terminalDefinitions = []terminalDefinition{
	{"open", "Open an interactive shell window in this session. Optionally type command and Enter. Waits for quiet by default (10 seconds). Use shell for one-shot commands.", "", "name cwd command wait timeout match ignoreCase", tool.EffectExecute},
	{"send", "Type into a window. Each key is text or a tmux key such as Enter, C-c, C-d, Escape, Tab, BSpace, Up, M-x or F1. Waits for quiet by default (5 seconds).", "window keys", "wait timeout match ignoreCase", tool.EffectExecute},
	{"read", "Read output since this session's agents last read it. No wait by default. A wait defaults to 10 seconds. If skipped is positive, read again at offset to recover the complete range without moving the cursor.", "window", "wait timeout match ignoreCase offset", tool.EffectRead},
	{"capture", "Return the visible screen as text with optional preceding lines. Does not advance the read cursor.", "window", "scrollback", tool.EffectRead},
	{"list", "List this session's windows, their numbers, names, openers, directories, running state and exit codes.", "", "", tool.EffectRead},
	{"close", "Close a window, terminating its shell and foreground job.", "window", "", tool.EffectExecute},
}

func IsTool(name string) bool {
	for _, d := range terminalDefinitions {
		if name == terminalPrefix+d.op {
			return true
		}
	}
	return false
}

func terminalOutputSchema(op string, hosted bool) json.RawMessage {
	field := func(kind, description string) map[string]any {
		return map[string]any{"type": kind, "description": description}
	}
	object := func(fields map[string]any, required string) map[string]any {
		return map[string]any{"type": "object", "properties": fields, "required": strings.Fields(required), "additionalProperties": false}
	}
	props := map[string]any{
		"window":   field("integer", "Session window number."),
		"terminal": field("string", "Stable terminal ID."),
	}
	required := "window terminal"
	if op != "close" {
		props["name"] = field("string", "Optional name, empty if unnamed.")
		props["cwd"] = field("string", "Workspace path or machine URI.")
		props["location"] = object(map[string]any{"machine": field("string", "Machine identifier."), "folder": field("string", "Initial working directory.")}, "machine folder")
		props["opener"] = map[string]any{"type": "string", "enum": []string{"agent", "person"}}
		props["running"] = field("boolean", "Whether the shell is still running.")
		props["status"] = map[string]any{"type": "string", "enum": []string{"opening", "running", "reconnecting", "interrupted", "exited", "closed"}}
		props["cols"] = field("integer", "Terminal width in columns.")
		props["rows"] = field("integer", "Terminal height in rows.")
		props["size"] = field("integer", "Stream length in bytes.")
		props["unread"] = field("boolean", "Whether the window has unread output in list.")
		props["exitCode"] = field("integer", "Shell exit code, if known.")
		props["foreground"] = field("string", "Program in front of the shell, absent at a prompt.")
		props["foregroundUnknown"] = field("boolean", "Present if the machine cannot identify foreground jobs.")
		props["error"] = field("string", "Connection error while reconnecting.")
		required += " name cwd location opener running status cols rows size unread"
	}
	switch op {
	case "list":
		props = map[string]any{"windows": map[string]any{"type": "array", "items": object(props, required)}}
		required = "windows"
	case "close":
		if hosted {
			props["pendingClose"] = field("boolean", "The window was removed but the remote shell may still be running. Shutdown will be retried on the original host.")
		}
	default:
		props["output"] = field("string", "New plain text or the visible screen. Supply offset to read beyond a preview.")
		props["screen"] = field("boolean", "Whether output is the current screen.")
		props["skipped"] = field("integer", "Characters omitted before the last 16384 characters.")
		props["offset"] = field("integer", "Start of the full range in bytes.")
		props["nextOffset"] = field("integer", "Byte position after this output.")
		if op != "capture" {
			props["waited"] = map[string]any{"type": "string", "enum": []string{"quiet", "exit", "match", "timeout", "closed", "interrupted"}}
		}
		required += " output screen skipped offset nextOffset"
	}
	schema, _ := json.Marshal(object(props, required))
	return schema
}

func (m *Manager) Tools() []tool.Tool {
	m.mu.Lock()
	hosted := m.saveHosted != nil
	m.mu.Unlock()
	fields := map[string]any{
		"window":     map[string]any{"anyOf": []any{map[string]any{"type": "string", "pattern": `^[^\n\r]+$`}, map[string]any{"type": "integer", "minimum": 1}}, "description": "Window name, terminal ID, or window number."},
		"name":       map[string]any{"type": "string", "pattern": `^[^\n\r]+$`, "description": "Optional unique window name."},
		"cwd":        map[string]any{"type": "string", "pattern": "^[^~]", "description": "Working directory, absolute or relative to the active workspace. Do not use ~."},
		"command":    map[string]any{"type": "string", "minLength": 1, "description": "Initial command. Enter is appended."},
		"keys":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "Text and key names in order. Include Enter to submit."},
		"wait":       map[string]any{"type": "string", "enum": []string{"quiet", "exit", "none"}, "description": "Wait for 500 ms without new output, shell exit, or return immediately. Ignored when match is present."},
		"match":      map[string]any{"type": "string", "minLength": 1, "description": "Multiline JavaScript regular expression, instead of wait."},
		"ignoreCase": map[string]any{"type": "boolean", "description": "Applies only to match."},
		"timeout":    map[string]any{"type": "number", "minimum": 0, "description": "Wait in seconds for match, quiet or exit. A timeout leaves the shell running."},
		"scrollback": map[string]any{"type": "integer", "minimum": 0, "description": "Preceding lines to include outside the alternate screen."},
		"offset":     map[string]any{"type": "integer", "minimum": 0, "description": "Raw byte offset returned by an earlier read, for retrieving skipped text."},
	}
	tools := make([]tool.Tool, 0, len(terminalDefinitions))
	for _, d := range terminalDefinitions {
		props := map[string]any{}
		for _, name := range strings.Fields(d.required + " " + d.optional) {
			props[name] = fields[name]
		}
		schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": strings.Fields(d.required), "additionalProperties": false})
		if d.op == "close" && hosted {
			d.description = "Remove a window and request shutdown of its shell and foreground job. pendingClose means remote shutdown is still unconfirmed."
		}
		def := tool.Definition{Name: terminalPrefix + d.op, Description: d.description, Effects: []tool.Effect{d.effect}, InputSchema: schema, OutputSchema: terminalOutputSchema(d.op, hosted)}
		item := tool.FuncWithCall(def, func(ctx context.Context, a terminalAction, call model.ToolCall) (tool.Result, error) {
			a.Op, a.RequestID = d.op, core.ScriptRequestID(ctx, call.ID)
			output, err := m.action(ctx, "", a)
			if err != nil {
				if errors.Is(err, codemode.ErrUncertain) {
					return tool.Result{}, err
				}
				if ctx.Err() != nil {
					return tool.Result{}, ctx.Err()
				}
				if errors.Is(err, errs.ErrNotFound) && d.op != "open" && d.op != "list" {
					return tool.ErrorResult("Terminal window not found. Check clara__terminal__list for a window name, ID or number."), nil
				}
				return tool.ErrorResult(err.Error()), nil
			}
			result := tool.TextResult(string(output))
			result.Paged = d.op == "read" && a.Offset != nil
			result.ScriptValue = json.RawMessage(output)
			var ref struct {
				Window   int    `json:"window"`
				Terminal string `json:"terminal"`
			}
			if json.Unmarshal(output, &ref) == nil && ref.Terminal != "" {
				data, _ := json.Marshal(ref)
				result.Metadata = string(data)
			}
			return result, nil
		})
		tools = append(tools, item)
	}
	return tools
}
