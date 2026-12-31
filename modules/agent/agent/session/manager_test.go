package session_test

import (
	"encoding/json"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationtitlejob"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	sessiontools "clara/internal/selected/agent/agent/session"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/models/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

func TestManagerCreateConversationModel(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	j, _ := agenttest.SupervisorTest(t, s)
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
	manager := agenttest.KnowledgeFixtureTool(t, s.SessionTools.Tools(j), "clara__session__make")
	invoke := func(t *testing.T, input string) tool.Result {
		t.Helper()
		result, err := manager.Run(ctx, model.ToolCall{ID: id.New("call"), Input: input})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	if result := invoke(t, `{"model_alias":"research"}`); !result.IsError || result.Content != relay.ErrModel.Error() {
		t.Fatalf("create without model catalog = %+v", result)
	}
	s.SelectModel = gateway.SelectModel

	for _, test := range []struct {
		name, input, wantError string
	}{
		{"missing alias", `{"reasoning_effort":"high"}`, "model_alias"},
		{"empty alias", `{"model_alias":"","reasoning_effort":"high"}`, "model_alias"},
		{"unknown alias", `{"model_alias":"unknown"}`, relay.ErrModel.Error()},
		{"API-only alias", `{"model_alias":"api-only"}`, relay.ErrModel.Error()},
		{"unsupported effort", `{"model_alias":"research","reasoning_effort":"max"}`, relay.ErrModel.Error()},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := invoke(t, test.input)
			if !result.IsError || !strings.Contains(result.Content, test.wantError) {
				t.Fatalf("create result = %+v, want error containing %q", result, test.wantError)
			}
			agenttest.CountTest(t, 0, s.DB.Conversation.Query().Where(conversation.KindEQ(conversation.KindOrdinary)))
			agenttest.CountTest(t, 0, s.DB.ConversationTitleJob.Query())
		})
	}

	for _, test := range []struct {
		name, input, alias, effort, runAlias string
	}{
		{"omitted", `{}`, "", "", "default"},
		{"explicit defaults", `{"model_alias":"","reasoning_effort":""}`, "", "", "default"},
		{"alias only", `{"model_alias":"research"}`, "research", "", "research"},
		{"alias and effort", `{"model_alias":"research","reasoning_effort":"high"}`, "research", "high", "research"},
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
			saved, err := s.Conversations.Get(ctx, j.Account, created.ID)
			if err != nil || saved.ModelAlias != test.alias || saved.ReasoningEffort != test.effort {
				t.Fatalf("saved model = %q, effort = %q, err = %v", saved.ModelAlias, saved.ReasoningEffort, err)
			}
			agenttest.CountTest(t, 1, s.DB.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(created.ID)))

			agenttest.DispatchTest(t, s, j, sessiontools.Request{ID: created.ID, Text: "\u6267\u884c\u4efb\u52a1"})
			first := agenttest.NextJob(t, s, created.ID)
			if first.ModelAlias != test.runAlias || first.Effort != test.effort {
				t.Fatalf("first run model = %q, effort = %q", first.ModelAlias, first.Effort)
			}
		})
	}
}
