package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/conversationtitlejob"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

func TestManagerCreateConversationModel(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j, _ := supervisorTest(t, s)
	const endpoint = "https://upstream.example"
	gateway, err := relay.New(s.DB, auth.Service{}, config.Env{}, s.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	channel, err := gateway.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "fixture", Endpoint: endpoint, Enabled: true, Protocols: []string{"responses"}, Models: []string{"upstream"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []relay.Model{
		{ID: "research", InternalEnabled: true, Efforts: []string{"high"}},
		{ID: "api-only", APIEnabled: true},
		{ID: "default", InternalEnabled: true},
	} {
		entry.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: "upstream"}}
		if _, err := gateway.PutModel(ctx, audit.Actor{}, entry); err != nil {
			t.Fatal(err)
		}
	}
	manager := s.manageTool(j)
	invoke := func(t *testing.T, input string) tool.Result {
		t.Helper()
		result, err := manager.Run(ctx, model.ToolCall{ID: id.New("call"), Name: "manage_conversations", Input: input})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	if result := invoke(t, `{"action":"create","model_alias":"research"}`); !result.IsError || result.Content != relay.ErrModel.Error() {
		t.Fatalf("create without model catalog = %+v", result)
	}
	s.SelectModel = gateway.SelectModel

	for _, test := range []struct {
		name, input, wantError string
	}{
		{"missing alias", `{"action":"create","reasoning_effort":"high"}`, "model_alias"},
		{"empty alias", `{"action":"create","model_alias":"","reasoning_effort":"high"}`, "model_alias"},
		{"unknown alias", `{"action":"create","model_alias":"unknown"}`, relay.ErrModel.Error()},
		{"API-only alias", `{"action":"create","model_alias":"api-only"}`, relay.ErrModel.Error()},
		{"unsupported effort", `{"action":"create","model_alias":"research","reasoning_effort":"max"}`, relay.ErrModel.Error()},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := invoke(t, test.input)
			if !result.IsError || !strings.Contains(result.Content, test.wantError) {
				t.Fatalf("create result = %+v, want error containing %q", result, test.wantError)
			}
			countTest(t, 0, s.DB.Conversation.Query().Where(conversation.KindEQ(conversation.KindOrdinary)))
			countTest(t, 0, s.DB.ConversationTitleJob.Query())
		})
	}

	for _, test := range []struct {
		name, input, alias, effort, runAlias string
	}{
		{"omitted", `{"action":"create"}`, "", "", "default"},
		{"explicit defaults", `{"action":"create","model_alias":"","reasoning_effort":""}`, "", "", "default"},
		{"alias only", `{"action":"create","model_alias":"research"}`, "research", "", "research"},
		{"alias and effort", `{"action":"create","model_alias":"research","reasoning_effort":"high"}`, "research", "high", "research"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := invoke(t, test.input)
			if result.IsError {
				t.Fatalf("create result = %+v", result)
			}
			var created ent.Conversation
			if err := json.Unmarshal([]byte(result.Content), &created); err != nil {
				t.Fatal(err)
			}
			if created.ModelAlias != test.alias || created.ReasoningEffort != test.effort {
				t.Fatalf("created model = %q, effort = %q", created.ModelAlias, created.ReasoningEffort)
			}
			saved, err := s.Get(ctx, j.account, created.ID)
			if err != nil || saved.ModelAlias != test.alias || saved.ReasoningEffort != test.effort {
				t.Fatalf("saved model = %q, effort = %q, err = %v", saved.ModelAlias, saved.ReasoningEffort, err)
			}
			countTest(t, 1, s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(created.ID)))

			dispatchTest(t, s, j, manageInput{ID: created.ID, Text: "\u6267\u884c\u4efb\u52a1"})
			first := nextJob(t, s, created.ID)
			if first.modelAlias != test.runAlias || first.effort != test.effort {
				t.Fatalf("first run model = %q, effort = %q", first.modelAlias, first.effort)
			}
		})
	}
}
