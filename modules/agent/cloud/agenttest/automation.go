package agenttest

import (
	"encoding/base64"
	"testing"

	"clara/internal/secret"
	"clara/internal/selected/agent/cloud"
)

func TestAutomationService(t *testing.T) *agent.Service {
	t.Helper()
	s := New(t)
	var err error
	s.AutomationSecrets, err = secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
