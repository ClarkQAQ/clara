package acptransport

import (
	"slices"
	"strconv"
	"strings"

	"clara/pkg/tool/question"
	acp "github.com/coder/acp-go-sdk"
)

// QuestionForm maps questions to numbered fields so user-provided IDs cannot
// collide with a field reserved for a custom answer.
func QuestionForm(questions []question.Question) acp.UnstableCreateElicitationRequest {
	schema := acp.UnstableElicitationSchema{Properties: map[string]any{}}
	for i, q := range questions {
		key := "q" + strconv.Itoa(i)
		field := map[string]any{"type": "string", "title": q.Text}
		if len(q.Options) > 0 {
			field["enum"] = slices.Clone(q.Options)
			schema.Properties[key+".other"] = map[string]any{"type": "string", "title": "Custom answer · " + q.Text}
		}
		schema.Properties[key] = field
	}
	return acp.NewUnstableCreateElicitationRequestForm(schema)
}

// QuestionAnswers restores question IDs and omits blank answers.
func QuestionAnswers(questions []question.Question, content map[string]any) map[string]string {
	answers := map[string]string{}
	for i, q := range questions {
		key := "q" + strconv.Itoa(i)
		value, _ := content[key].(string)
		if custom, _ := content[key+".other"].(string); strings.TrimSpace(custom) != "" {
			value = custom
		}
		if strings.TrimSpace(value) != "" {
			answers[q.ID] = value
		}
	}
	return answers
}
