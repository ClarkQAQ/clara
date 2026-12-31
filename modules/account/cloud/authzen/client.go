package authzen

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"clara/internal/apperror"
	"clara/internal/config"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/httputil"
	"github.com/maypok86/otter/v2"
	"golang.org/x/net/idna"
)

const (
	discoveryPath = "/.well-known/authzen-configuration"
	maxResponse   = 64 << 10
)

var (
	ErrDenied      = apperror.New("nostr_admission_denied", "This Nostr public key does not meet the admission requirement")
	ErrUnavailable = apperror.New("nostr_admission_unavailable", "Nostr admission verification is temporarily unavailable")
)

type Client struct {
	ctx          context.Context
	cancel       context.CancelFunc
	settings     *runtimesettings.Store
	token        string
	origin       string
	endpoint     atomic.Pointer[string]
	discoverGate chan struct{}
	decisions    *otter.Cache[decisionKey, bool]
}

type decisionKey struct {
	pubkey   string
	action   string
	revision int64
}

func New(ctx context.Context, cfg config.Env, stores ...*runtimesettings.Store) (*Client, error) {
	ttl := cfg.NostrAuthZENCacheTTL
	if ttl < 0 {
		return nil, errors.New("NOSTR_AUTHZEN_CACHE_TTL must be zero or positive")
	}
	discover := cfg.NostrAuthZENPDPURL != ""
	explicit := cfg.NostrAuthZENEvaluationURL != ""
	if !discover && !explicit && cfg.NostrAuthZENToken == "" {
		return nil, nil
	}
	if discover == explicit {
		return nil, errors.New("set exactly one NOSTR_AUTHZEN_PDP_URL or NOSTR_AUTHZEN_EVALUATION_URL")
	}
	if cfg.NostrAuthZENToken == "" || strings.IndexFunc(cfg.NostrAuthZENToken, func(r rune) bool { return r <= ' ' || r >= 0x7f }) != -1 {
		return nil, errors.New("invalid NOSTR_AUTHZEN_TOKEN")
	}
	var settings *runtimesettings.Store
	if len(stores) > 0 {
		settings = stores[0]
	}
	address := cfg.NostrAuthZENEvaluationURL
	if discover {
		address = cfg.NostrAuthZENPDPURL
	}
	endpoint, origin, err := parseEndpoint(address)
	if err != nil {
		return nil, err
	}
	if discover && endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/" {
		return nil, errors.New("NOSTR_AUTHZEN_PDP_URL must be an HTTP or HTTPS origin")
	}
	ctx, cancel := context.WithCancel(ctx)
	client := &Client{
		ctx: ctx, cancel: cancel, origin: origin, token: cfg.NostrAuthZENToken,
		settings:     settings,
		discoverGate: make(chan struct{}, 1),
	}
	if ttl > 0 {
		client.decisions = otter.Must(&otter.Options[decisionKey, bool]{
			MaximumSize: 10_000, ExpiryCalculator: otter.ExpiryWriting[decisionKey, bool](ttl),
		})
	}
	if explicit {
		client.endpoint.Store(&address)
	}
	return client, nil
}

func (c *Client) Configured() bool { return c != nil }

func (c *Client) Close() {
	if c == nil {
		return
	}
	c.cancel()
	if c.decisions != nil {
		c.decisions.StopAllGoroutines()
	}
}

// Check applies the admission requirement to a public key verified by NIP-98.
func (c *Client) Check(ctx context.Context, pubkey string, requirement runtimesettings.NostrAdmission, revision int64) error {
	var action string
	switch requirement {
	case runtimesettings.NostrAdmissionOff:
		return nil
	case runtimesettings.NostrAdmissionCustodied:
		action = "is_custodied"
	case runtimesettings.NostrAdmissionPhoneVerified:
		action = "is_custodied_and_phone_verified"
	default:
		return ErrUnavailable
	}
	if c == nil || c.ctx.Err() != nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	key := decisionKey{pubkey: pubkey, action: action, revision: revision}
	var allowed bool
	var err error
	if c.decisions == nil {
		allowed, err = c.evaluate(ctx, key)
	} else {
		// Revisions isolate cached decisions even when a requirement is switched off and back on.
		allowed, err = c.decisions.Get(ctx, key, otter.LoaderFunc[decisionKey, bool](c.evaluate))
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !allowed {
		return ErrDenied
	}
	return nil
}

type entity struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type action struct {
	Name string `json:"name"`
}

type evaluation struct {
	Subject  entity `json:"subject"`
	Resource entity `json:"resource"`
	Action   action `json:"action"`
}

func (c *Client) evaluate(ctx context.Context, key decisionKey) (bool, error) {
	endpoint, err := c.evaluationEndpoint(ctx)
	if err != nil {
		return false, err
	}
	payload, err := json.Marshal(evaluation{
		Subject:  entity{Type: "nostr-pubkey", ID: key.pubkey},
		Resource: entity{Type: "nostr-bunker", ID: c.origin},
		Action:   action{Name: key.action},
	})
	if err != nil {
		return false, err
	}
	var response struct {
		Decision *bool `json:"decision"`
	}
	if err := c.request(ctx, http.MethodPost, endpoint, bytes.NewReader(payload), &response); err != nil {
		return false, fmt.Errorf("AuthZEN evaluation: %w", err)
	}
	if response.Decision == nil {
		return false, errors.New("AuthZEN response omitted decision")
	}
	return *response.Decision, nil
}

func (c *Client) evaluationEndpoint(ctx context.Context) (string, error) {
	if endpoint := c.endpoint.Load(); endpoint != nil {
		return *endpoint, nil
	}
	select {
	case c.discoverGate <- struct{}{}:
		defer func() { <-c.discoverGate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if endpoint := c.endpoint.Load(); endpoint != nil {
		return *endpoint, nil
	}
	var metadata struct {
		PDP      string `json:"policy_decision_point"`
		Endpoint string `json:"access_evaluation_endpoint"`
	}
	if err := c.request(ctx, http.MethodGet, c.origin+discoveryPath, nil, &metadata); err != nil {
		return "", fmt.Errorf("AuthZEN discovery: %w", err)
	}
	_, origin, err := parseEndpoint(metadata.Endpoint)
	if err != nil || origin != c.origin || metadata.PDP != c.origin {
		return "", errors.New("AuthZEN discovery returned an invalid gateway origin")
	}
	c.endpoint.Store(&metadata.Endpoint)
	return metadata.Endpoint, nil
}

func (c *Client) request(ctx context.Context, method, endpoint string, body io.Reader, target any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := httputil.Client(c.settings.Limits().HTTPTimeout)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d", res.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("expected a JSON response")
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(payload) > maxResponse {
		return errors.New("AuthZEN response is too large")
	}
	return json.Unmarshal(payload, target)
}

func parseEndpoint(address string) (*url.URL, string, error) {
	invalid := errors.New("invalid AuthZEN endpoint URL")
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		strings.Contains(address, "#") || strings.HasSuffix(endpoint.Host, ":") || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, "", invalid
	}
	host := strings.ToLower(endpoint.Hostname())
	if address, err := netip.ParseAddr(host); err == nil {
		if address.Zone() != "" {
			return nil, "", invalid
		}
		host = address.String()
		if address.Is4In6() {
			b := address.Unmap().As4()
			host = fmt.Sprintf("::ffff:%x:%x", uint16(b[0])<<8|uint16(b[1]), uint16(b[2])<<8|uint16(b[3]))
		}
	} else {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil || host == "" {
			return nil, "", invalid
		}
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if rawPort := endpoint.Port(); rawPort != "" {
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return nil, "", invalid
		}
		if (endpoint.Scheme == "https" && port != 443) || (endpoint.Scheme == "http" && port != 80) {
			authority = net.JoinHostPort(host, strconv.FormatUint(port, 10))
		}
	}
	return endpoint, endpoint.Scheme + "://" + authority, nil
}
