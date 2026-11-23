package speech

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

	"clara-cloud/internal/cache"
	"clara-cloud/internal/config"
	"clara-cloud/internal/runtimesettings"
)

var (
	// ErrNotConfigured reports that speech was not enabled for this deployment.
	ErrNotConfigured = errors.New("speech is not configured")
	// ErrBusy reports that every Breeze generation slot is occupied.
	ErrBusy = errors.New("speech service is busy")
	// ErrUnknownVoice reports that the configured alias has no Breeze voice.
	ErrUnknownVoice = errors.New("speech voice is unknown")
	// ErrUnavailable reports that Breeze could not be reached or answered badly.
	ErrUnavailable = errors.New("speech service is unavailable")
)

var cacheRevisionKey = []byte(rand.Text())

// Client is the deployment's shared view of one Breeze server.
type Client struct {
	httpBase    *url.URL
	explicitWS  string
	voices      map[string]string
	aliases     []string
	defaultName string
	instruction string
	cfgScale    float64
	seed        int
	timeout     time.Duration
	maxAudio    int64
	http        *http.Client
	configErr   error

	discoveredWS *cache.Cache[struct{}, string]
}

// New builds a speech client without making network requests. A malformed
// optional configuration disables speech and is reported by Error.
func New(cfg config.Env) *Client {
	settings := runtimesettings.Speech{
		DefaultVoice: cfg.SpeechDefaultVoice, Instruction: cfg.SpeechInstruction,
		CFGScale: cfg.SpeechCFGScale, Seed: cfg.SpeechSeed,
		RequestTimeout: cfg.SpeechRequestTimeout, MaxAudioBytes: cfg.SpeechMaxAudioBytes,
	}
	for _, item := range cfg.SpeechVoices {
		for entry := range strings.SplitSeq(item, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			alias, target, ok := strings.Cut(entry, ":")
			if !ok {
				return &Client{configErr: fmt.Errorf("SPEECH_VOICES: %q must be alias:voice_id", entry)}
			}
			settings.Voices = append(settings.Voices, runtimesettings.Voice{Alias: strings.TrimSpace(alias), ID: strings.TrimSpace(target)})
		}
	}
	return newClient(cfg.SpeechHTTPURL, cfg.SpeechWSURL, settings)
}

func newClient(httpURL, wsURL string, settings runtimesettings.Speech) *Client {
	c := &Client{
		explicitWS: strings.TrimSpace(wsURL), voices: make(map[string]string, len(settings.Voices)),
		instruction: strings.TrimSpace(settings.Instruction), cfgScale: settings.CFGScale, seed: settings.Seed,
		timeout: settings.RequestTimeout, maxAudio: settings.MaxAudioBytes,
	}
	if c.instruction == "" {
		c.instruction = "Speak clearly and naturally."
	}
	if c.timeout <= 0 {
		c.timeout = 10 * time.Minute
	}
	c.http = newHTTPClient(c.timeout)

	rawURL := strings.TrimSpace(httpURL)
	if rawURL == "" {
		return c
	}
	base, err := url.Parse(rawURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		c.configErr = errors.New("SPEECH_HTTP_URL: invalid HTTP URL")
		return c
	}
	if c.explicitWS != "" {
		ws, err := url.Parse(c.explicitWS)
		if err != nil || ws.Hostname() == "" {
			c.configErr = errors.New("SPEECH_WS_URL: invalid WebSocket URL")
			return c
		}
		switch ws.Scheme {
		case "http":
			ws.Scheme = "ws"
		case "https":
			ws.Scheme = "wss"
		case "ws", "wss":
		default:
			c.configErr = errors.New("SPEECH_WS_URL: expected http, https, ws, or wss")
			return c
		}
		c.explicitWS = ws.String()
	}

	for _, voice := range settings.Voices {
		if !runtimesettings.ValidVoiceAlias(voice.Alias) {
			c.configErr = fmt.Errorf("invalid alias %q", voice.Alias)
			return c
		}
		if !runtimesettings.ValidVoiceID(voice.ID) {
			c.configErr = fmt.Errorf("invalid voice id %q", voice.ID)
			return c
		}
		if _, exists := c.voices[voice.Alias]; exists {
			c.configErr = fmt.Errorf("duplicate voice alias %q", voice.Alias)
			return c
		}
		c.aliases = append(c.aliases, voice.Alias)
		c.voices[voice.Alias] = voice.ID
	}
	if len(c.aliases) == 0 {
		return c
	}
	c.defaultName = strings.TrimSpace(settings.DefaultVoice)
	if c.defaultName == "" {
		c.defaultName = c.aliases[0]
	}
	if _, ok := c.voices[c.defaultName]; !ok {
		c.configErr = fmt.Errorf("SPEECH_DEFAULT_VOICE: %q is not configured", c.defaultName)
		return c
	}
	base.Path = strings.TrimRight(base.Path, "/")
	base.RawQuery = ""
	base.Fragment = ""
	c.httpBase = base
	if c.explicitWS == "" {
		c.discoveredWS = cache.New[struct{}, string](cache.SpeechAddress)
	}
	return c
}

func (c *Client) Close() {
	if c != nil && c.discoveredWS != nil {
		c.discoveredWS.Close()
	}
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

// Aliases returns the configured account-facing names in deployment order.
func (c *Client) Aliases() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.aliases...)
}

// Resolve turns an account alias into the Breeze voice id.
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
	return target, nil
}

// SelectedAlias resolves an account preference against the current voice list.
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

func (c *Client) Timeout() time.Duration {
	if c == nil || c.timeout <= 0 {
		return 10 * time.Minute
	}
	return c.timeout
}

// CacheRevision identifies the effective generation parameters in this process.
func (c *Client) CacheRevision(voice string) string {
	target, err := c.Resolve(voice)
	if err != nil {
		return ""
	}
	digest := hmac.New(sha256.New, cacheRevisionKey)
	payload := struct {
		Target      string
		Instruction string
		CFGScale    float64
		Seed        int
	}{target, c.instruction, c.cfgScale, c.seed}
	if err := json.NewEncoder(digest).Encode(payload); err != nil {
		return ""
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// Instruction is the deployment's default delivery direction.
func (c *Client) Instruction() string {
	if c == nil {
		return ""
	}
	return c.instruction
}
