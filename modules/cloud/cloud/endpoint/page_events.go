package endpoint

import (
	v1 "clara/internal/rpc/cloud/v1"
)

func AnswerPreview(event *v1.Event) bool {
	return event.Kind == "text.delta" || event.Kind == "reasoning.preview"
}
