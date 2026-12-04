package desktop

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"connectrpc.com/connect"
)

type Credentials interface {
	Load(instance string) (string, error)
	Save(instance, token string) error
	Delete(instance string) error
}

type Options struct {
	Home, Cloud, Code  string
	FrontendDevURL     string
	Credentials        Credentials
	OpenBrowser        func(string) error
	ChooseFolder       func() (string, error)
	PreferencesChanged func(Preferences)
}

type Preferences struct {
	MenuBar    bool   `json:"menuBar"`
	Background bool   `json:"background"`
	Location   string `json:"location"`
}

type configuration struct {
	Preferences
	Instance string `json:"instance"`
	Account  string `json:"account"`
	Device   string `json:"device"`
}

type status struct {
	Preferences
	Instance      string `json:"instance"`
	Authenticated bool   `json:"authenticated"`
	Connecting    bool   `json:"connecting"`
	LoginError    string `json:"loginError,omitempty"`
}

type Application struct {
	options                  Options
	ctx                      context.Context
	cancel                   context.CancelFunc
	server                   *http.Server
	origin, launchKey, uiKey string
	frontendDev              http.Handler

	mu         sync.Mutex
	config     configuration
	profile    *profile
	login      *loginAttempt
	loginError string
}

func Start(options Options) (*Application, string, error) {
	if options.Home == "" || options.Code == "" || options.Credentials == nil {
		return nil, "", errors.New("desktop requires a data directory, Code executable, and credential store")
	}
	frontendDev, err := newFrontendDevProxy(options.FrontendDevURL)
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(options.Home, 0700); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithCancel(context.Background())
	app := &Application{
		options: options, ctx: ctx, cancel: cancel, frontendDev: frontendDev,
		launchKey: randomKey(), uiKey: randomKey(),
		config: configuration{Preferences: Preferences{MenuBar: true, Background: true, Location: "cloud"}},
	}
	if options.Cloud != "" {
		app.config.Instance, _ = normalizeInstance(options.Cloud)
	}
	if err := readJSON(app.configFile(), &app.config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		cancel()
		return nil, "", fmt.Errorf("read desktop configuration: %w", err)
	}
	if app.config.Device == "" {
		app.config.Device = randomKey()
		if err := writeJSON(app.configFile(), app.config); err != nil {
			cancel()
			return nil, "", err
		}
	}
	if app.config.Account != "" {
		token, err := options.Credentials.Load(app.config.Instance)
		if err != nil {
			slog.Warn("Could not load Desktop session", "error", err)
			app.loginError = "credential_store"
		} else if token != "" {
			if err := app.activate(app.config.Instance, app.config.Account, token); err != nil {
				cancel()
				return nil, "", err
			}
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return nil, "", err
	}
	app.origin = "http://" + listener.Addr().String()
	app.server = &http.Server{Handler: app, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		if err := app.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Desktop WebUI stopped", "error", err)
		}
	}()
	app.mu.Lock()
	if app.profile != nil {
		app.profile.start(app.origin)
	}
	app.mu.Unlock()
	return app, app.origin + "/?desktop=" + app.launchKey, nil
}

func (a *Application) Close() {
	a.cancel()
	_ = a.server.Close()
	a.mu.Lock()
	active := a.profile
	a.profile = nil
	a.mu.Unlock()
	if active != nil {
		active.close()
	}
}

func (a *Application) Preferences() Preferences {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Preferences
}

func (a *Application) configFile() string { return filepath.Join(a.options.Home, "state.json") }

func (a *Application) activate(instance, account, token string) error {
	sum := sha256.Sum256([]byte(instance + "\x00" + account))
	home := filepath.Join(a.options.Home, "accounts", fmt.Sprintf("%x", sum))
	active, err := openProfile(a.ctx, home, instance, token, a.config.Device, a.options.Code, a.expire)
	if err != nil {
		return err
	}
	a.profile = active
	return nil
}

func (a *Application) expire(active *profile) {
	a.mu.Lock()
	if a.profile != active {
		a.mu.Unlock()
		return
	}
	a.profile = nil
	a.loginError = "session_expired"
	instance := a.config.Instance
	err := a.options.Credentials.Delete(instance)
	a.mu.Unlock()
	active.close()
	if err != nil {
		slog.Warn("Could not remove expired Desktop session", "error", err)
	}
}

func (a *Application) cloudSession() (*profile, status) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.profile, status{
		Preferences: a.config.Preferences, Instance: a.config.Instance,
		Authenticated: a.profile != nil, Connecting: a.login != nil, LoginError: a.loginError,
	}
}

func normalizeInstance(input string) (string, error) {
	address := strings.TrimSpace(input)
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", errors.New("invalid Cloud origin")
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) {
		return "", errors.New("Cloud requires HTTPS")
	}
	if u.Scheme == "https" && u.Port() == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	u.Path = ""
	return u.String(), nil
}

func randomKey() string { return base64.RawURLEncoding.EncodeToString(randBytes()) }
func randBytes() []byte {
	var value [32]byte
	rand.Read(value[:])
	return value[:]
}

func readJSON(path string, value any) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, value)
}

func writeJSON(path string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeFile(path, body)
}

func writeFile(path string, body []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".desktop-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(body)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

var cloudHTTP = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func cloudClient(instance string) cloudv1connect.CloudServiceClient {
	return cloudv1connect.NewCloudServiceClient(cloudHTTP, instance+"/api/rpc")
}

func authorized[T any](token string, value *T) *connect.Request[T] {
	request := connect.NewRequest(value)
	request.Header().Set("Authorization", "Bearer "+token)
	return request
}
