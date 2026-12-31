package agenttest

import (
	"encoding/base64"
	"testing"

	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/models/cloud"
)

func UseTestModelRelay(t *testing.T, s *agent.Service, endpoint, protocol string, efforts ...string) {
	t.Helper()
	UseTestModelRelayWithModel(t, s, endpoint, protocol, relay.Model{Efforts: efforts})
}

func UseTestModelRelayWithModel(t *testing.T, s *agent.Service, endpoint, protocol string, model relay.Model) {
	t.Helper()
	UseTestModelRelayChannel(t, s, endpoint, protocol, model, nil)
}

func UseTestModelRelayChannel(t *testing.T, s *agent.Service, endpoint, protocol string, model relay.Model, parameters *string) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	gateway, err := relay.New(s.DB, auth.Service{DB: s.DB}, cfg, s.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	channel, err := gateway.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "fixture", Endpoint: endpoint, Enabled: true, Protocols: []string{protocol}, Models: []string{"fixture"}, Parameters: parameters,
	})
	if err != nil {
		t.Fatal(err)
	}
	model.ID = "fixture"
	model.InternalEnabled = true
	model.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: "fixture"}}
	if _, err := gateway.PutModel(ctx, audit.Actor{}, model); err != nil {
		t.Fatal(err)
	}
	s.ResolveModel = gateway.AgentModel
}
