package subagent

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"clara/pkg/model/schema"
)

type subagentModelChoice struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Thinking string `json:"thinking" description:"Reasoning level supported by the selected model. Use off for none."`
}

type subagentOffer struct {
	Name  string `json:"name"`
	About string `json:"about"`
}

type subagentRow struct {
	Name         string               `json:"name"`
	Conversation string               `json:"conversation"`
	State        string               `json:"state"`
	Model        *subagentModelChoice `json:"model"`
	Location     *Location            `json:"location"`
	Tools        []string             `json:"tools"`
	Archived     bool                 `json:"archived"`
}

func (spec *Spec) selectModel(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	spec.Model, spec.Reasoning, spec.script.provider = "", "", ""
	if raw[0] != '{' {
		return json.Unmarshal(raw, &spec.Model)
	}
	var choice subagentModelChoice
	if err := json.Unmarshal(raw, &choice); err != nil {
		return err
	}
	spec.Model, spec.Reasoning, spec.script.provider = choice.Model, choice.Thinking, choice.Provider
	if spec.Reasoning == "off" {
		spec.Reasoning = "none"
	}
	return nil
}

func (spec Spec) checkProvider(setup Setup) error {
	if spec.script != nil && spec.script.provider != "" && setup.Provider != spec.script.provider {
		return errors.New("the selected model belongs to a different provider")
	}
	return nil
}

func subagentSchemaFor[T any]() map[string]any {
	return schema.ToMap(schema.Generate(reflect.TypeFor[T]()))
}

func subagentInput(update bool) json.RawMessage {
	var params map[string]any
	if update {
		params = subagentSchemaFor[subagentUpdate]()
	} else {
		params = subagentSchemaFor[subagentSpawn]()
	}
	fields := params["properties"].(map[string]any)
	nullable := func(s map[string]any) map[string]any {
		return map[string]any{"anyOf": []any{s, map[string]any{"type": "null"}}}
	}
	choice := subagentSchemaFor[subagentModelChoice]()
	if update {
		fields["reasoning"] = nullable(map[string]any{"type": "string", "description": "Overrides model.thinking. Null restores the default."})
	}
	fields["model"] = map[string]any{"description": "Model name, full provider choice or null to inherit.", "anyOf": []any{choice, map[string]any{"type": "string"}, map[string]any{"type": "null"}}}
	fields["location"] = nullable(subagentSchemaFor[Location]())
	fields["tools"] = map[string]any{"type": []string{"array", "null"}, "items": map[string]string{"type": "string"}, "description": "Direct tools or namespaces from list. Unknown names are ignored. Null inherits. An empty list allows only an answer."}
	params["additionalProperties"] = false
	raw, _ := json.Marshal(params)
	return raw
}

func subagentOutput(action string) json.RawMessage {
	type output = map[string]any
	object := func(fields output, required ...string) output {
		s := output{"type": "object", "properties": fields}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	text := output{"type": "string"}
	ok := output{"type": "boolean", "const": true}
	array := func(item output) output { return output{"type": "array", "items": item} }
	reply := output{"type": "object"}
	waited := output{"anyOf": []any{object(output{"text": text}, "text"), object(output{"result": reply}, "result"), object(output{"error": text}, "error")}}
	var shape output
	switch action {
	case "list", "config":
		row := subagentSchemaFor[subagentRow]()
		fields := row["properties"].(map[string]any)
		for _, key := range []string{"model", "location", "tools"} {
			fields[key] = output{"anyOf": []any{fields[key], output{"type": "null"}}}
		}
		shape = row
		if action == "list" {
			shape = object(output{"agents": array(row), "tools": array(subagentSchemaFor[subagentOffer]())}, "agents")
		}
	case "spawn":
		ack := object(output{"name": text, "conversation": text, "tools": array(text), "note": text}, "name", "conversation", "tools")
		shape = output{"anyOf": []any{waited, ack}}
	case "send":
		shape = output{"anyOf": []any{waited, object(output{"sent": ok}, "sent")}}
	case "answer":
		shape = object(output{"state": output{"type": "string", "enum": []string{"working", "idle", "failed", "stopped"}}, "text": text, "result": reply}, "state")
	case "configure":
		shape = object(output{"updated": ok, "tools": array(text), "note": text}, "updated", "note")
	case "stop":
		shape = object(output{"stopped": ok}, "stopped")
	}
	raw, _ := json.Marshal(shape)
	return raw
}

func subagentOffers(names []string) []subagentOffer {
	var out []subagentOffer
	for _, name := range names {
		var about string
		switch name {
		case "read":
			about = "Read UTF-8 text files."
		case "view":
			about = "Inspect an image."
		case "write":
			about = "Create or overwrite a file."
		case "edit":
			about = "Replace unique text in a file."
		case "shell":
			about = "Run one shell command."
		case "handoff":
			about = "Start fresh context in this conversation."
		case "codemode":
			about = "Run JavaScript and call tools."
		case "clara__terminal":
			about = "Work in shared terminal windows."
		case "clara__library":
			about = "Find, inspect and manage library files."
		case "clara":
			about = "Use the host tools available to the assigned role."
		default:
			about = "Use the tools in " + name + "."
		}
		out = append(out, subagentOffer{name, about})
	}
	return out
}

func recognizedSubagentTools(names, offered []string) []string {
	if names == nil {
		return nil
	}
	var result = []string{}
	for _, name := range names {
		if slices.Contains(offered, name) && !slices.Contains(result, name) {
			result = append(result, name)
		}
	}
	return result
}

func grantedSubagentTools(selectors, allowed []string) []string {
	granted := []string{}
	if len(allowed) == 0 || selectors != nil && len(selectors) == 0 {
		return granted
	}
	for _, name := range subagentCapabilities(allowed) {
		if name == "codemode" || selectors == nil || slices.Contains(selectors, name) {
			granted = append(granted, name)
		}
	}
	for _, op := range []string{"send", "answer", "list"} {
		name := subagentPrefix + op
		if slices.Contains(allowed, name) {
			granted = append(granted, name)
		}
	}
	return granted
}

func (info Info) row(main bool) subagentRow {
	tools := info.Tools
	if !main && info.inherited {
		tools = nil
	}
	location := info.resolvedLocation
	if location == nil {
		location = info.Location
	}
	return subagentRow{Name: info.Name, Conversation: info.ID, State: subagentState(info), Model: info.choice, Location: location, Tools: tools, Archived: info.Archived}
}
