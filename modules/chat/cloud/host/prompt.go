package host

import "encoding/json"

func PromptJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
