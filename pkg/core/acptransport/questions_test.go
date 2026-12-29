package acptransport

import (
	"maps"
	"testing"

	"clara/pkg/tool/question"
)

func TestQuestionFormKeepsIDsSeparate(t *testing.T) {
	questions := []question.Question{
		{ID: "q0.other", Text: "Pick", Options: []string{"a", "b"}},
		{ID: "q0", Text: "Free text"},
		{ID: "skip", Text: "Optional"},
	}
	form := QuestionForm(questions)
	properties := form.Form.RequestedSchema.Properties
	if len(properties) != 4 || properties["q0.other"] == nil || properties["q1.other"] != nil {
		t.Fatalf("properties: %+v", properties)
	}
	questions[0].Options[0] = "changed"
	if values := properties["q0"].(map[string]any)["enum"].([]string); values[0] != "a" {
		t.Fatal("form retained mutable option slice")
	}
	answers := QuestionAnswers(questions, map[string]any{"q0": "b", "q0.other": "other", "q1": "answer", "q2": " "})
	if !maps.Equal(answers, map[string]string{"q0.other": "other", "q0": "answer"}) {
		t.Fatalf("answers: %+v", answers)
	}
}
