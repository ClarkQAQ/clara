package openai

import "encoding/json"

// CodeModeArguments wraps raw JavaScript exactly once at the Responses boundary.
// Even valid JSON can itself be the entire script.
func CodeModeArguments(source string) string {
	data, _ := json.Marshal(map[string]string{"code": source})
	return string(data)
}

// FunctionArguments also handles scripts saved as source before the JSON envelope.
func FunctionArguments(name, arguments string) string {
	if name == "codemode" && !json.Valid([]byte(arguments)) {
		return CodeModeArguments(arguments)
	}
	return arguments
}

// CodeModeSource also accepts unwrapped source from older conversation records.
func CodeModeSource(arguments string) string {
	var input struct {
		Code *string `json:"code"`
	}
	if json.Unmarshal([]byte(arguments), &input) == nil && input.Code != nil {
		return *input.Code
	}
	return arguments
}

// CodeModeSourceHint is removed when a relay converts a custom tool to JSON.
const CodeModeSourceHint = " Send the JavaScript source directly, without JSON wrapping or Markdown fences."
