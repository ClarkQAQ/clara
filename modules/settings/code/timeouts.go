package setting

import (
	"cmp"
	"context"
	"math"
	"path/filepath"
	"time"

	"clara/internal/selected/devices/code"
	"clara/pkg/core"
	"clara/pkg/util/httputil"
)

type Timeouts struct {
	LoginSeconds         int `json:"login_seconds"`
	HTTPSeconds          int `json:"http_seconds"`
	CloudRequestSeconds  int `json:"cloud_request_seconds"`
	DeviceConnectSeconds int `json:"device_connect_seconds"`
	SessionWriteSeconds  int `json:"session_write_seconds"`
	ClipboardSeconds     int `json:"clipboard_seconds"`
}

func validDuration(value int, unit time.Duration) bool {
	return value >= 0 && int64(value) <= math.MaxInt64/int64(unit)
}

func (c Config) validateTimeouts() error {
	// SQLite's busy_timeout pragma accepts signed 32-bit milliseconds.
	if c.Timeouts.SessionWriteSeconds > math.MaxInt32/1000 {
		return c.invalid("timeouts.session_write_seconds", "SQLite busy_timeout can represent at most 2147483 seconds")
	}
	for name, value := range map[string]int{
		"login_seconds": c.Timeouts.LoginSeconds,
		"http_seconds":  c.Timeouts.HTTPSeconds,

		"session_write_seconds": c.Timeouts.SessionWriteSeconds,
		"clipboard_seconds":     c.Timeouts.ClipboardSeconds,
	} {
		if !validDuration(value, time.Second) {
			return c.invalid("timeouts."+name, "must be a nonnegative duration in seconds")
		}
	}
	return nil
}

// UserTimeouts lets account and device commands run independently of a workspace or provider.
func UserTimeouts(home string, overrides []string) (Timeouts, error) {
	path := filepath.Join(home, "settings.json")
	layers := configLayers{fields: map[string]any{}, origins: map[string]string{}}
	// Login, logout and device must remain usable even with a broken settings file.
	if settings, _, err := readObject(path); err == nil {
		layers.apply(settings, path)
	}
	if err := layers.applyOverrides(overrides); err != nil {
		return Timeouts{}, err
	}
	c, err := decodeConfig(map[string]any{"timeouts": layers.fields["timeouts"]}, layers.origins)
	if err != nil {
		return Timeouts{}, err
	}
	c.Origins = layers.origins
	return c.Timeouts, c.validateTimeouts()
}

func (t Timeouts) SessionWrite() time.Duration {
	return time.Duration(t.SessionWriteSeconds) * time.Second
}

func (t Timeouts) Clipboard() time.Duration {
	return cmp.Or(time.Duration(t.ClipboardSeconds)*time.Second, 4*time.Second)
}

func (t Timeouts) HTTP() time.Duration {
	return cmp.Or(time.Duration(t.HTTPSeconds)*time.Second, httputil.DefaultTimeout)
}

func (t Timeouts) Context(ctx context.Context) context.Context {
	if t.SessionWriteSeconds > 0 {
		limits := core.ToolLimitsFrom(ctx)
		limits.PersistTimeout = t.SessionWrite()
		ctx = core.WithToolLimits(ctx, limits)
	}
	return deviceagent.WithTimeouts(ctx, deviceagent.Timeouts{
		Login:   time.Duration(t.LoginSeconds) * time.Second,
		Request: t.HTTP(),
	})
}
