package deviceagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"clara/pkg/appwire"
)

const (
	Browser    = "browser"
	DeviceCode = "device-code"
)

type LoginOptions struct {
	Instance  string
	Method    string
	LocalPage bool
	Edit      bool // Let an interactive login change an existing session.
	Prompt    func(context.Context, string, string) (string, string, error)
	Show      func(LoginLink)
}

type LoginLink struct {
	URL             string
	UserCode        string
	VerificationURI string
}

func (l LoginLink) Message() string {
	message := "Open this link to sign in to Clara Cloud:\n" + l.URL
	if l.UserCode == "" {
		return message
	}
	message += "\nCode: " + l.UserCode
	if l.VerificationURI != "" && l.VerificationURI != l.URL {
		message += "\nOr enter the code at " + l.VerificationURI
	}
	return message
}

func SSH() bool {
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CLIENT") != ""
}

func RecommendedMethod() string {
	return recommendedMethod(runtime.GOOS)
}

func recommendedMethod(platform string) string {
	if SSH() || platform == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return DeviceCode
	}
	return Browser
}

type deviceGrant struct {
	link     LoginLink
	code     string
	expires  time.Time
	interval time.Duration
}

func startDeviceGrant(ctx context.Context, instance string) (deviceGrant, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout(ctx))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, instance+"/api/desktop/device/code", nil)
	if err != nil {
		return deviceGrant{}, err
	}
	res, err := cloudHTTP.Do(req)
	if err != nil {
		return deviceGrant{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return deviceGrant{}, fmt.Errorf("request device code: %s", res.Status)
	}
	var a appwire.DeviceAuthorization
	if err := json.NewDecoder(res.Body).Decode(&a); err != nil {
		return deviceGrant{}, err
	}
	if a.DeviceCode == "" || a.UserCode == "" || a.VerificationURI == "" || a.ExpiresIn <= 0 {
		return deviceGrant{}, errors.New("invalid Cloud device authorization response")
	}
	if a.Interval <= 0 {
		a.Interval = 5
	}
	address := func(uri string) string {
		if strings.HasPrefix(uri, "/") {
			return instance + uri
		}
		return uri
	}
	link := LoginLink{URL: address(a.VerificationURIComplete), VerificationURI: address(a.VerificationURI), UserCode: a.UserCode}
	if link.URL == "" {
		link.URL = link.VerificationURI
	}
	return deviceGrant{link: link, code: a.DeviceCode, expires: time.Now().Add(time.Duration(a.ExpiresIn) * time.Second), interval: time.Duration(a.Interval) * time.Second}, nil
}

var (
	errPending     = errors.New("waiting for authorization")
	errSlowDown    = errors.New("slow down")
	errExpired     = errors.New("device code expired, sign in again")
	errDenied      = errors.New("device authorization denied")
	errUnavailable = errors.New("temporary Cloud connection failure")
)

func pollDeviceGrant(ctx context.Context, instance, device string, g deviceGrant) (Session, error) {
	ctx, cancel := context.WithDeadlineCause(ctx, g.expires, errExpired)
	defer cancel()
	delay := g.interval
	for {
		select {
		case <-ctx.Done():
			return Session{}, context.Cause(ctx)
		case <-time.After(delay):
		}
		session, err := exchange(ctx, grant{instance: instance, device: &g}, device)
		if ctx.Err() != nil {
			return Session{}, context.Cause(ctx)
		}
		switch {
		case errors.Is(err, errPending):
			delay = g.interval
		case errors.Is(err, errSlowDown):
			g.interval += 5 * time.Second
			delay = g.interval
		case errors.Is(err, errUnavailable):
			delay *= 2
		default:
			return session, err
		}
	}
}

func deviceExchangeError(res *http.Response) error {
	var result struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&result)
	switch result.Error {
	case "authorization_pending":
		return errPending
	case "slow_down":
		return errSlowDown
	case "expired_token":
		return errExpired
	case "access_denied":
		return errDenied
	}
	if res.StatusCode >= 500 {
		return errUnavailable
	}
	return fmt.Errorf("device token exchange failed: %s", res.Status)
}
