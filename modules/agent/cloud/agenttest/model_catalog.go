package agenttest

import (
	"context"
	"encoding/json"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
)

func UseModelCatalog(t *testing.T, s *agent.Service, models ...relay.Model) {
	t.Helper()
	routing := &relay.Service{DB: s.DB}
	s.ListModels, s.SelectModel, s.ResolveModel = routing.Models, routing.SelectModel, routing.AgentModel
	for _, entry := range models {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB.ManagedModel.Create().SetID(entry.ID).SetConfig(string(raw)).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

type TaskModelFixture struct {
	InputImageCapture
	Entry relay.Model
}

func (m *TaskModelFixture) Model() string { return m.Entry.ID }

func (m *TaskModelFixture) ModelPrompts() (string, string) {
	return m.Entry.AllRequestsPrompt, m.Entry.AgentPrompt
}

func (m *TaskModelFixture) ReasoningLevels() []string { return m.Entry.Efforts }

func (m *TaskModelFixture) ImageLimits() runtimesettings.ModelLimits { return m.Entry.Limits }

func CaptureTaskModels(t *testing.T, s *agent.Service, entries ...relay.Model) map[string]*TaskModelFixture {
	t.Helper()
	UseModelCatalog(t, s, entries...)
	models := make(map[string]*TaskModelFixture)
	for _, entry := range entries {
		fixture := &TaskModelFixture{Entry: entry}
		fixture.Modalities = entry.Modalities
		models[entry.ID] = fixture
	}
	s.ResolveModel = func(_ context.Context, _, alias, _ string) (model.LanguageModel, error) {
		if models[alias] == nil {
			return nil, relay.ErrModel
		}
		return models[alias], nil
	}
	return models
}
