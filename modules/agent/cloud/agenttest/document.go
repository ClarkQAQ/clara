package agenttest

import (
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/testutil/toolfixture"
)

func EnablePaidTool(t *testing.T, s *agent.Service, ch toolchannel.Channel) {
	t.Helper()
	s.ToolChannels = toolfixture.Enable(t, s.DB, ch)
	if err := s.ToolChannels.Wallet.EnsureCurrency(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Account.UpdateOneID("one").SetBillingBalance("1").Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
}
