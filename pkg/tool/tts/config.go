// Package tts streams speech from Breeze, audio.cpp and DeepSeek providers.
package tts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"clara/pkg/tool/audio"
	"clara/pkg/tool/audiocpp"
	"clara/pkg/util/cache"
	"clara/pkg/util/httputil"
)

var (
	// ErrNotConfigured reports that speech is not configured.
	ErrNotConfigured = errors.New("speech is not configured")
	// ErrBusy reports that every generation slot is occupied.
	ErrBusy   = errors.New("speech service is busy")
	ErrNoText = errors.New("the text cannot be synthesized")
	// ErrUnknownVoice reports that the configured alias has no matching voice.
	ErrUnknownVoice = errors.New("speech voice is unknown")
	// ErrUnavailable reports that the provider could not be reached or answered badly.
	ErrUnavailable = errors.New("speech service is unavailable")
)

var cacheRevisionKey = []byte(rand.Text())

// Config supplies speech provider settings. The optional discovery cache can
// be shared across clients using the same Breeze endpoint.
type Config struct {
	ID                                       string
	Revision                                 int64
	Provider, Model, Endpoint, Secret, WSURL string
	FilterMarkdown                           bool
	Voice                                    audio.VoiceConfig
	Discovery                                *cache.Cache[string, string]
}

// Client uses a single speech channel snapshot for the whole request.
type Client struct {
	discovery      *cache.Cache[string, string]
	channelID      string
	revision       int64
	provider       string
	secret         string
	filterMarkdown bool
	httpBase       *url.URL
	explicitWS     string
	voices         map[string]audio.Voice
	synthesis      audiocpp.Synthesis
	aliases        []string
	defaultName    string
	instruction    string
	cfgScale       float64
	seed           int
	timeout        time.Duration
	maxAudio       int64
	http           *http.Client
	configErr      error
}

// New builds a speech client without making network requests.
func New(ch Config) *Client {
	settings := ch.Voice
	c := &Client{
		discovery: ch.Discovery, channelID: ch.ID, revision: ch.Revision, provider: ch.Provider,
		secret: ch.Secret, filterMarkdown: ch.FilterMarkdown,
		explicitWS: strings.TrimSpace(ch.WSURL), voices: make(map[string]audio.Voice, len(settings.Voices)),
		instruction: strings.TrimSpace(settings.Instruction), cfgScale: settings.CFGScale, seed: settings.Seed,
		timeout: settings.RequestTimeout, maxAudio: settings.MaxAudioBytes,
		http: httputil.Client(settings.RequestTimeout),
	}
	if c.instruction == "" {
		c.instruction = "Speak clearly and naturally."
	}

	rawURL := strings.TrimSpace(ch.Endpoint)
	if rawURL == "" {
		return c
	}
	base, err := url.Parse(rawURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		c.configErr = errors.New("invalid speech HTTP URL")
		return c
	}
	if c.explicitWS != "" {
		ws, err := url.Parse(c.explicitWS)
		if err != nil || ws.Hostname() == "" {
			c.configErr = errors.New("invalid speech WebSocket URL")
			return c
		}
		switch ws.Scheme {
		case "http":
			ws.Scheme = "ws"
		case "https":
			ws.Scheme = "wss"
		case "ws", "wss":
		default:
			c.configErr = errors.New("invalid speech WebSocket URL scheme")
			return c
		}
		c.explicitWS = ws.String()
	}

	if ch.Provider == "audiocpp" {
		if ch.Model == "" {
			c.configErr = errors.New("missing audio model")
			return c
		}
		c.synthesis = audiocpp.Synthesis{
			Client:        audiocpp.Client{Endpoint: base.String(), Model: ch.Model, HTTP: c.http},
			Format:        audiocpp.Format{SampleRate: int(settings.SampleRate), Channels: int(settings.Channels)},
			MaxAudioBytes: c.maxAudio,
		}
	}
	for _, voice := range settings.Voices {
		if !audio.ValidVoiceAlias(voice.Alias) {
			c.configErr = fmt.Errorf("invalid alias %q", voice.Alias)
			return c
		}
		if !voice.ValidFor(ch.Provider) {
			c.configErr = fmt.Errorf("invalid voice id %q", voice.ID)
			return c
		}
		if _, exists := c.voices[voice.Alias]; exists {
			c.configErr = fmt.Errorf("duplicate voice alias %q", voice.Alias)
			return c
		}
		c.aliases = append(c.aliases, voice.Alias)
		c.voices[voice.Alias] = voice
	}
	if len(c.aliases) == 0 {
		return c
	}
	c.defaultName = strings.TrimSpace(settings.DefaultVoice)
	if c.defaultName == "" {
		c.defaultName = c.aliases[0]
	}
	if _, ok := c.voices[c.defaultName]; !ok {
		c.configErr = fmt.Errorf("default voice %q is not configured", c.defaultName)
		return c
	}
	base.Path = strings.TrimRight(base.Path, "/")
	base.RawQuery = ""
	base.Fragment = ""
	c.httpBase = base
	return c
}

// Enabled reports whether synthesis has a configured endpoint and voice.
func (c *Client) Enabled() bool { return c != nil && c.httpBase != nil }

// Error reports a configuration problem that keeps speech disabled.
func (c *Client) Error() string {
	if c == nil || c.configErr == nil {
		return ""
	}
	return c.configErr.Error()
}

// Aliases returns the voice aliases in configured order.
func (c *Client) Aliases() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.aliases...)
}

// Resolve turns a voice alias into the provider voice ID.
func (c *Client) Resolve(alias string) (string, error) {
	if c == nil || !c.Enabled() {
		if c != nil && c.configErr != nil {
			return "", c.configErr
		}
		return "", ErrNotConfigured
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		alias = c.defaultName
	}
	target, ok := c.voices[alias]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownVoice, alias)
	}
	return target.ID, nil
}

// SelectedAlias resolves a preferred alias against the current voice list.
func (c *Client) SelectedAlias(alias string) string {
	if !c.Enabled() {
		return ""
	}
	alias = strings.TrimSpace(alias)
	if _, exists := c.voices[alias]; exists {
		return alias
	}
	return c.defaultName
}

// CacheRevision identifies the effective generation parameters in this process.
func (c *Client) CacheRevision(voice string) string {
	target, err := c.Resolve(voice)
	if err != nil {
		return ""
	}
	digest := hmac.New(sha256.New, cacheRevisionKey)
	payload := struct {
		ChannelID      string
		Revision       int64
		Provider       string
		FilterMarkdown bool
		Target         string
		Model          string
		Builtin        bool
		Instruction    string
		CFGScale       float64
		Seed           int
	}{c.channelID, c.revision, c.provider, c.filterMarkdown, target, c.synthesis.Client.Model, c.voices[c.SelectedAlias(voice)].Builtin, c.instruction, c.cfgScale, c.seed}
	if err := json.NewEncoder(digest).Encode(payload); err != nil {
		return ""
	}
	return hex.EncodeToString(digest.Sum(nil))
}
