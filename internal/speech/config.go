package speech

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"clara-cloud/internal/config"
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

var voiceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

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

	mu    sync.Mutex
	wsURL string
}

// New builds a speech client without making network requests. A malformed
// optional configuration disables speech and is reported by Error.
func New(cfg config.Env) *Client {
	c := &Client{
		explicitWS:  strings.TrimSpace(cfg.SpeechWSURL),
		voices:      map[string]string{},
		instruction: strings.TrimSpace(cfg.SpeechInstruction),
		cfgScale:    cfg.SpeechCFGScale,
		seed:        cfg.SpeechSeed,
		timeout:     cfg.SpeechRequestTimeout,
		maxAudio:    cfg.SpeechMaxAudioBytes,
		http:        newHTTPClient(cfg.SpeechRequestTimeout),
	}
	if c.instruction == "" {
		c.instruction = "Speak clearly and naturally."
	}
	if c.timeout <= 0 {
		c.timeout = 10 * time.Minute
	}
	rawURL := strings.TrimSpace(cfg.SpeechHTTPURL)
	if rawURL == "" {
		return c
	}
	base, err := url.Parse(rawURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		c.configErr = fmt.Errorf("SPEECH_HTTP_URL: invalid HTTP URL %q", rawURL)
		return c
	}
	if c.explicitWS != "" {
		ws, err := url.Parse(c.explicitWS)
		if err != nil || (ws.Scheme != "ws" && ws.Scheme != "wss") || ws.Host == "" {
			c.configErr = fmt.Errorf("SPEECH_WS_URL: invalid WebSocket URL %q", c.explicitWS)
			return c
		}
	}
	base.Path = strings.TrimRight(base.Path, "/")
	base.RawQuery = ""
	base.Fragment = ""
	c.httpBase = base
	if err := c.parseVoices(cfg.SpeechVoices, cfg.SpeechDefaultVoice); err != nil {
		c.configErr = err
		return c
	}
	return c
}

func (c *Client) parseVoices(values []string, configuredDefault string) error {
	for _, item := range values {
		for _, entry := range strings.Split(item, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			parts := strings.Split(entry, ":")
			if len(parts) != 2 {
				return fmt.Errorf("SPEECH_VOICES: %q must be alias:voice_id", entry)
			}
			alias := strings.TrimSpace(parts[0])
			target := strings.TrimSpace(parts[1])
			if !validVoiceAlias(alias) {
				return fmt.Errorf("SPEECH_VOICES: invalid alias %q", alias)
			}
			if !voiceID.MatchString(target) {
				return fmt.Errorf("SPEECH_VOICES: invalid voice id %q", target)
			}
			if _, exists := c.voices[alias]; exists {
				return fmt.Errorf("SPEECH_VOICES: duplicate alias %q", alias)
			}
			c.aliases = append(c.aliases, alias)
			c.voices[alias] = target
		}
	}
	if len(c.aliases) == 0 {
		return errors.New("SPEECH_VOICES: at least one alias:voice_id is required")
	}
	c.defaultName = strings.TrimSpace(configuredDefault)
	if c.defaultName == "" {
		c.defaultName = c.aliases[0]
	}
	if _, ok := c.voices[c.defaultName]; !ok {
		return fmt.Errorf("SPEECH_DEFAULT_VOICE: %q is not configured", c.defaultName)
	}
	return nil
}

// validVoiceAlias keeps account-facing names readable in any language while
// reserving the characters that structure SPEECH_VOICES.
func validVoiceAlias(alias string) bool {
	count := 0
	for _, character := range alias {
		if !unicode.IsLetter(character) &&
			!unicode.IsNumber(character) &&
			!unicode.IsMark(character) &&
			character != '_' &&
			character != '-' {
			return false
		}
		count++
		if count > 64 {
			return false
		}
	}
	return count > 0
}

// Enabled reports whether the HTTP endpoint was configured, whether or not it
// is currently reachable.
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

// DefaultAlias names the voice used when an account has no valid preference.
func (c *Client) DefaultAlias() string {
	if c == nil {
		return ""
	}
	return c.defaultName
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

// Instruction is the deployment's default delivery direction.
func (c *Client) Instruction() string {
	if c == nil {
		return ""
	}
	return c.instruction
}
