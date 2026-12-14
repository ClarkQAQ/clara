package toolchannel

import (
	"testing"

	"clara/internal/runtimesettings"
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
		{Kind: Speech, Provider: "deepseek", Voice: runtimesettings.Speech{Voices: []runtimesettings.Voice{{Alias: "Demo", ID: "unknown"}}}},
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
