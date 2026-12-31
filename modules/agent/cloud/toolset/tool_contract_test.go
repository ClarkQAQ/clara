package toolset_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	contexttools "clara/internal/selected/agent/agent/context"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/agenttest"
	remindertools "clara/internal/selected/calendar/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/redaction"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestCloudToolContracts(t *testing.T) {
	s := agenttest.New(t)
	j, _ := agenttest.SupervisorTest(t, s)
	j.Documents, j.ASR = &recognition.DocumentSession{}, &recognition.ASRSession{}
	personal, _ := s.Tools.Assemble(j)
	ordinary, _ := s.Tools.Assemble(turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary", Account: j.Account}})
	vision := &viewtools.Session{Limits: imagelimits.Limits{Supported: true}}
	items := append(vision.AppendTool(ordinary), personal...)

	items = append(items, s.Speech.SpeechTool(j, toolchannel.Channel{}), ticktools.ReportTickTool(&turnstate.TickOrganizationReport{}, time.Hour))
	items = append(items, new(contexttools.Editor).Tools(nil)...)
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
	validate(msgcontract.FaceExpressionToolName, map[string]any{"status": "emitted", "expression": "happy", "expires_at": float64(42)})
	validate(redaction.ImageViewToolName, map[string]any{"type": "image", "reference": "ref", "text": "caption"})
	validate("clara__message__send", map[string]any{"status": "delivered", "message_id": "#42", "delivered_types": []any{"file"}})
	validate(msgcontract.InboxReadToolName, `{"message":{"id":9007199254740993}}`)
	chat := agenttest.OrdinaryTest(t, s)
	for name, input := range map[string]string{
		"clara__session__config":            `{"id":"` + chat.ID + `"}`,
		"clara__session__list":              "{}",
		"clara__project__list":              "{}",
		"clara__channel__list":              "{}",
		"clara__tick__manage_subscriptions": `{"action":"list"}`,
		remindertools.List:                  "{}",
		remindertools.Make:                  `{"kind":"task","title":"Review"}`,
		"clara__context__list":              "{}",
		"clara__library__stat":              `{"path":"local:///mnt"}`,
		"clara__library__list":              `{"query":"Review"}`,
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
		if name == remindertools.Make {
			id := value.(map[string]any)["id"].(string)
			read, err := catalog[remindertools.Read].Run(t.Context(), model.ToolCall{Input: `{"id":"` + id + `"}`})
			if err != nil || read.IsError || json.Unmarshal([]byte(read.Content), &value) != nil {
				t.Fatalf("clara__reminder__read: %v %s", err, read.Content)
			}
			validate(remindertools.Read, value)
		}
	}
}

func TestCloudToolParameterErrors(t *testing.T) {
	s := agenttest.New(t)
	j, _ := agenttest.SupervisorTest(t, s)
	items, _ := s.Tools.Assemble(j)
	catalog := make(map[string]tool.Tool)
	for _, item := range items {
		catalog[item.Info().Name] = item
	}
	for _, tc := range []struct{ name, input, want string }{
		{"clara__session__list", `{"action":"create"}`, "action"},
		{"clara__project__make", `{"project":{}}`, "title"},
		{"clara__project__list", `{"action":"delete"}`, "action"},
		{"clara__session__send", `{"id":"target","text":"repair","rework":"report"}`, "rework"},
		{"clara__session__send", `{"id":"target","text":"send","queue_action":"clear","queue_version":0}`, "mode=steer"},
		{"clara__session__send", `{"id":"target","text":"send","mode":"steer","queue_action":"clear"}`, "queue_version"},
		{"clara__message__send", `{"channel":"web"}`, "text"},
		{"clara__message__send", `{"channel":"web","text":"reply","purpose":"result"}`, "report_ids"},
		{"clara__context__list", `{"around_seq":1,"before_seq":2}`, "around_seq"},
		{"clara__context__list", `{"offset":1}`, "message_id"},
		{"clara__context__list", `{"feedback_before_revision":1,"feedback_after_revision":2}`, "feedback_after_revision"},
		{"clara__library__list", `{"query":"x","pattern":"*"}`, "pattern"},
		{"clara__tick__manage_subscriptions", `{"action":"put"}`, "target"},
		{"clara__tick__manage_subscriptions", `{"action":"delete"}`, "id"},
		{remindertools.Make, `{"kind":"task","title":"test","due_date":"2026-01-01","due_at":"2026-01-01T12:00:00Z"}`, "due_at"},
		{remindertools.List, `{"from_date":"2026-01-01"}`, "until_date"},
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

func TestFileOperationErrorsIdentifyPublishedName(t *testing.T) {
	s := agenttest.New(t)
	j, _ := agenttest.SupervisorTest(t, s)
	items, _ := s.Tools.Assemble(j)
	for _, tc := range []struct{ name, input, field string }{
		{"clara__library__search", `{"path":"/mnt"}`, "query"},
		{"clara__library__copy", `{"from":"/mnt"}`, "to"},
		{"clara__transfer__move", `{"from":"local:///mnt/doc","to":"device://desk/doc","wrong":true}`, "wrong"},
	} {
		item := agenttest.KnowledgeFixtureTool(t, items, tc.name)
		got, err := item.Run(t.Context(), model.ToolCall{Name: "spoof", Input: tc.input})
		if err != nil || !got.IsError || !strings.HasPrefix(got.Content, tc.name+": invalid arguments:") ||
			!strings.Contains(got.Content, tc.field) || !strings.Contains(got.Content, "Allowed fields:") {
			t.Errorf("%s returned %q, %v", tc.name, got.Content, err)
		}
	}
}
