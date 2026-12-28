package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/internal/calendar"
	"clara/internal/toolchannel"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestCloudToolContracts(t *testing.T) {
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	j, _ := supervisorTest(t, s)
	j.documents, j.asr = &documentSession{}, &asrSession{}
	personal, _ := s.assembleTools(j)
	ordinary, _ := s.assembleTools(job{kind: "ordinary", account: j.account})
	vision := &imageViewSession{limits: imageLimits{supported: true}}
	items := append(vision.appendTool(ordinary), personal...)
	items = append(items, vision.pdfTools()...)
	items = append(items, vision.pdfReadTool(nil), s.speechTool(j, toolchannel.Channel{}), reportTickTool(&tickOrganizationReport{}, time.Hour))
	items = append(items, new(contextEditor).tools(nil)...)
	catalog := make(map[string]tool.Tool)
	outputs := make(map[string]*jsonschema.Resolved)
	for _, item := range items {
		info := item.Info()
		catalog[info.Name] = item
		if info.InputSchema == nil {
			t.Errorf("%s lacks input schema", info.Name)
		}
		var output jsonschema.Schema
		if err := json.Unmarshal(info.OutputSchema, &output); err != nil {
			t.Errorf("%s output schema: %v", info.Name, err)
			continue
		}
		resolved, err := output.Resolve(nil)
		if err != nil {
			t.Errorf("%s output schema: %v", info.Name, err)
			continue
		}
		outputs[info.Name] = resolved
	}
	validate := func(name string, value any) {
		t.Helper()
		if outputs[name] == nil {
			t.Fatalf("missing tool output for %s", name)
		}
		if err := outputs[name].Validate(value); err != nil {
			t.Errorf("%s output mismatch: %v", name, err)
		}
	}
	validate(faceExpressionToolName, map[string]any{"status": "emitted", "expression": "happy", "expires_at": float64(42)})
	validate(imageViewToolName, map[string]any{"type": "image", "reference": "ref", "text": "caption"})
	validate("message_send", map[string]any{"status": "delivered", "message_id": "#42", "delivered_types": []any{"file"}})
	validate(inboxReadToolName, `{"message":{"id":9007199254740993}}`)
	chat := ordinaryTest(t, s)
	for name, input := range map[string]string{
		"clara__session__config":    `{"id":"` + chat.ID + `"}`,
		"manage_conversations":      `{"action":"list"}`,
		"clara__project__list":      "{}",
		"clara__review__list":       "{}",
		"channel_list":              "{}",
		"manage_tick_subscriptions": `{"action":"list"}`,
		calendarListToolName:        "{}",
		calendarCreateToolName:      `{"kind":"task","title":"Review"}`,
		"message_search":            "{}",
		"conversation_search":       "{}",
		"stat":                      `{"path":"local:///mnt"}`,
		"search":                    `{"query":"Review"}`,
	} {
		if catalog[name] == nil {
			t.Fatalf("missing tool %s", name)
		}
		result, err := catalog[name].Run(t.Context(), model.ToolCall{ID: "schema-" + name, Name: name, Input: input})
		if err != nil || result.IsError {
			t.Errorf("%s: %v %s", name, err, result.Content)
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(result.Content), &value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		validate(name, value)
		if name == calendarCreateToolName {
			id := value.(map[string]any)["id"].(string)
			read, err := catalog[calendarGetToolName].Run(t.Context(), model.ToolCall{Input: `{"id":"` + id + `"}`})
			if err != nil || read.IsError || json.Unmarshal([]byte(read.Content), &value) != nil {
				t.Fatalf("calendar_get: %v %s", err, read.Content)
			}
			validate(calendarGetToolName, value)
		}
	}
}

func TestCloudToolParameterErrors(t *testing.T) {
	s := testService(t)
	s.Calendar = calendar.New(s.DB)
	j, _ := supervisorTest(t, s)
	items, _ := s.assembleTools(j)
	catalog := make(map[string]tool.Tool)
	for _, item := range items {
		catalog[item.Info().Name] = item
	}
	for _, tc := range []struct{ name, input, want string }{
		{"manage_conversations", `{"action":"create"}`, "action"},
		{"clara__project__make", `{"project":{}}`, "title"},
		{"clara__project__list", `{"action":"delete"}`, "action"},
		{"clara__agent_to_agent__send", `{"id":"target","text":"repair","rework":"report"}`, "supersedes"},
		{"clara__agent_to_agent__send", `{"id":"target","text":"send","queue_action":"clear"}`, "mode=steer"},
		{"message_send", `{"channel":"web"}`, "text"},
		{"message_send", `{"channel":"web","text":"reply","purpose":"result"}`, "report_ids"},
		{"message_search", `{"around_seq":1,"before_seq":2}`, "around_seq"},
		{"message_search", `{"offset":1}`, "message_id"},
		{"message_search", `{"feedback_before_revision":1,"feedback_after_revision":2}`, "feedback_after_revision"},
		{"search", `{}`, "query"},
		{"manage_tick_subscriptions", `{"action":"put"}`, "target"},
		{"manage_tick_subscriptions", `{"action":"delete"}`, "id"},
		{calendarCreateToolName, `{"kind":"task","title":"test","due_date":"2026-01-01","due_at":"2026-01-01T12:00:00Z"}`, "due_at"},
		{calendarListToolName, `{"from_date":"2026-01-01"}`, "until_date"},
	} {
		item := catalog[tc.name]
		if item == nil {
			t.Fatalf("missing tool %s", tc.name)
		}
		result, err := item.Run(t.Context(), model.ToolCall{ID: "check", Name: tc.name, Input: tc.input})
		message := result.Content
		if err != nil {
			message = err.Error()
		}
		if (err == nil && !result.IsError) || !strings.Contains(message, tc.want) {
			t.Errorf("%s(%s): got %q, want error mentioning %q", tc.name, tc.input, message, tc.want)
		}
	}
}
