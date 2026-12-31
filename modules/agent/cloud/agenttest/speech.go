package agenttest

import (
	"testing"
	"time"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/tool/audio"
)

func EnableTestSpeech(t *testing.T, s *agent.Service, endpoint string) {
	t.Helper()
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{
		Kind: toolchannel.Speech, Provider: "breeze", Endpoint: endpoint,
		Voice: runtimesettings.Speech{
			Voices:         []audio.Voice{{Alias: "default", ID: "default_voice"}, {Alias: "warm", ID: "other_voice"}},
			RequestTimeout: 2 * time.Second,
		},
	})
}
