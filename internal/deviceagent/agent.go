// Package deviceagent connects a local Clara Code worker to a Cloud account.
package deviceagent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clara/internal/filelock"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"connectrpc.com/connect"
)

// Credentials stores this device installation's tokens by normalized Cloud origin.
// Delete also succeeds when there is no saved token.
type Credentials interface {
	Load(instance string) (string, error)
	Save(instance, token string) error
	Delete(instance string) error
}

// Options identifies an installation and its dedicated credential store.
type Options struct {
	Home, Code  string
	Credentials Credentials
}

type configuration struct {
	Instance string `json:"instance"`
	Account  string `json:"account"`
	Device   string `json:"device"`
}

type Agent struct {
	options     Options
	mu          sync.Mutex
	lock        *os.File
	operations  sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
	config      configuration
	profile     *profile
	cancelLogin context.CancelFunc
}

// Open takes exclusive ownership of Home and restores its device identity.
// Call Close before opening the same installation again.
func Open(options Options) (*Agent, error) {
	if options.Home == "" || options.Code == "" || options.Credentials == nil {
		return nil, errors.New("a data directory, Clara Code executable and credential store are required")
	}
	home, err := filepath.Abs(options.Home)
	if err != nil {
		return nil, err
	}
	options.Home = home
	if filepath.Base(options.Code) != options.Code {
		options.Code, err = filepath.Abs(options.Code)
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	lock, err := filelock.Try(filepath.Join(home, "device-agent.lock"))
	if err != nil {
		return nil, fmt.Errorf("lock device home: %w", err)
	}
	a := &Agent{options: options, lock: lock}
	if err := readJSON(a.configFile(), &a.config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Join(fmt.Errorf("read device configuration: %w", err), lock.Close())
	}
	if a.config.Device == "" {
		a.config.Device = randomKey()
		if err := writeJSON(a.configFile(), a.config); err != nil {
			return nil, errors.Join(err, lock.Close())
		}
	}
	return a, nil
}

// Close cancels pending authorization, stops the running worker, and releases Home.
func (a *Agent) Close() error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		lock := a.lock
		a.lock = nil
		if a.cancelLogin != nil {
			a.cancelLogin()
		}
		if a.profile != nil {
			a.profile.cancel(context.Canceled)
		}
		a.mu.Unlock()
		if lock != nil {
			a.operations.Wait()
			a.closeErr = lock.Close()
		}
	})
	return a.closeErr
}

func (a *Agent) configFile() string { return filepath.Join(a.options.Home, "state.json") }

func (a *Agent) accountHome() string {
	sum := sha256.Sum256([]byte(a.config.Instance + "\x00" + a.config.Account))
	return filepath.Join(a.options.Home, "accounts", fmt.Sprintf("%x", sum))
}

// ShareFolder controls which folders the signed-in account can use remotely.
func (a *Agent) ShareFolder(path string, shared bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lock == nil {
		return os.ErrClosed
	}
	if a.config.Account == "" {
		return ErrSignedOut
	}
	if a.profile == nil {
		token, err := a.options.Credentials.Load(a.config.Instance)
		if err != nil {
			return err
		}
		if token == "" {
			return ErrSignedOut
		}
	}
	return setFolderShared(a.accountHome(), path, shared)
}

// Run serves reverse calls until ctx is canceled or the device session is revoked.
// A rejected credential is cleared and reported as ErrSignedOut.
func (a *Agent) Run(ctx context.Context) error {
	p, err := a.startProfile(ctx)
	if err != nil {
		return err
	}
	defer a.operations.Done()
	defer func() {
		p.close()
		a.mu.Lock()
		a.profile = nil
		a.mu.Unlock()
	}()
	listener, err := new(net.ListenConfig).Listen(p.ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	p.origin = "http://" + listener.Addr().String()
	server := &http.Server{
		Handler:           http.HandlerFunc(p.serveModel),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return p.ctx },
	}
	defer server.Close()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.cancel(err)
		}
	}()
	p.connect()
	cause := context.Cause(p.ctx)
	if errors.Is(cause, ErrSignedOut) {
		a.mu.Lock()
		err = a.clearSession()
		a.mu.Unlock()
		return errors.Join(cause, err)
	}
	return cause
}

func (a *Agent) startProfile(ctx context.Context) (*profile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lock == nil {
		return nil, os.ErrClosed
	}
	if a.profile != nil {
		return nil, errors.New("the device agent is already running")
	}
	if a.config.Account == "" {
		return nil, ErrSignedOut
	}
	token, err := a.options.Credentials.Load(a.config.Instance)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, ErrSignedOut
	}
	active, err := openProfile(ctx, a.accountHome(), a.config.Instance, token, a.config.Device, a.options.Code)
	if err != nil {
		return nil, err
	}
	a.profile = active
	a.operations.Add(1)
	return active, nil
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
	loopback := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return "", errors.New("the Cloud origin requires HTTPS")
	}
	if u.Scheme == "https" && u.Port() == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	}
	u.Path = ""
	return u.String(), nil
}

func randomKey() string {
	var value [32]byte
	rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:])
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
	file, err := os.CreateTemp(filepath.Dir(path), ".device-agent-*")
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
