package toolchannel

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/tool/audio"
)

func TestNormalizeChannel(t *testing.T) {
	ch := Channel{Kind: Speech, Name: " Narrator ", Provider: "deepseek", Endpoint: "https://example.com/base/v1/",
		HasSecret: true, Enabled: true, FetchEnabled: true, FetchPrice: "1", Price: "0.00000001"}
	if err := ch.normalize(); err != nil {
		t.Fatal(err)
	}
	if ch.Endpoint != "https://example.com/base" || ch.Name != "Narrator" || ch.FetchEnabled || ch.FetchPrice != "" ||
		len(ch.Voice.Voices) != 2 || ch.Voice.Voices[0].ID != "stella" || ch.Voice.Voices[1].ID != "tide" ||
		ch.Voice.DefaultVoice != ch.Voice.Voices[0].Alias {
		t.Fatalf("unexpected speech configuration: %+v", ch)
	}
	ch = Channel{Kind: Search, Provider: "openserp", Name: "Local", Endpoint: "http://localhost:7000", Enabled: true}
	if err := ch.normalize(); err != nil || ch.Price != "0" || ch.FetchPrice != "0" || ch.FetchEnabled {
		t.Fatalf("free search: %+v, %v", ch, err)
	}
}

func TestInvalidChannel(t *testing.T) {
	for _, ch := range []Channel{
		{Kind: Document, Provider: "openserp", Endpoint: "https://example.com"},
		{Kind: ASR, Provider: "breeze", Endpoint: "https://example.com"},
		{Kind: ASR, Provider: "deepseek", Enabled: true},
		{Kind: Search, Provider: "deepseek", FetchPrice: "-1"},
		{Kind: Search, Provider: "deepseek", Price: "0.000000001"},
		{Kind: Speech, Provider: "deepseek", Voice: runtimesettings.Speech{Voices: []audio.Voice{{Alias: "Demo", ID: "unknown"}}}},
		{Kind: Speech, Provider: "breeze", Endpoint: "http://localhost", Enabled: true},
		{Kind: Speech, Provider: "breeze", Endpoint: "http://localhost", WSURL: "invalid"},
		{Kind: Document, Provider: "deepseek", Enabled: true},
	} {
		ch.Name = "Test"
		if ch.normalize() == nil {
			t.Errorf("accepted invalid channel: %+v", ch)
		}
	}
}

func TestLegacySpeechTimeoutAndInheritance(t *testing.T) {
	ch, err := decode(&ent.ToolChannel{Kind: Speech, Config: []byte(`{"voice":{"request_timeout_ns":95000000000}}`)})
	if err != nil || ch.Voice.RequestTimeout != 0 || ch.Limits.SpeechTimeout != 95*time.Second {
		t.Fatalf("legacy timeout did not migrate: %+v, %v", ch, err)
	}
	system := runtimesettings.DefaultLimits()
	system.ToolTimeout = 20 * time.Minute
	ch.defaults = &system
	cfg := ch.SpeechConfig()
	if cfg.Voice.RequestTimeout != 95*time.Second {
		t.Fatalf("unexpected Breeze configuration: %+v", cfg)
	}
	ch.Limits.SpeechTimeout = 0
	if got := ch.SpeechConfig().Voice.RequestTimeout; got != system.ToolTimeout {
		t.Fatalf("reset deadline = %s, want %s", got, system.ToolTimeout)
	}
	raw, err := json.Marshal(ch)
	if err != nil || bytes.Contains(raw, []byte("request_timeout_ns")) || bytes.Contains(raw, []byte("speech_timeout")) {
		t.Fatalf("saved an inherited timeout: %s, %v", raw, err)
	}
	legacy, err := decode(&ent.ToolChannel{Kind: Speech, Config: []byte(`{"voice":{"request_timeout_ns":600000000000}}`)})
	if err != nil || legacy.Limits.SpeechTimeout != 0 || legacy.Voice.RequestTimeout != 0 {
		t.Fatalf("legacy automatic timeout prevented inheritance: %+v, %v", legacy, err)
	}
	legacy.defaults = &system
	if got := legacy.SpeechConfig().Voice.RequestTimeout; got != system.ToolTimeout {
		t.Fatalf("legacy automatic timeout did not follow system settings: %s", got)
	}
}
