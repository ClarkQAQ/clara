package deviceagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sync"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/pkg/appwire"
	"connectrpc.com/connect"
)

const callbackPath = "/oauth/callback"

// Login waits for a loopback PKCE callback. openBrowser should launch the
// Cloud consent page and return promptly.
func (a *Agent) Login(ctx context.Context, instance string, openBrowser func(string) error) error {
	if openBrowser == nil {
		return errors.New("a browser authorization callback is required")
	}
	instance, err := normalizeInstance(instance)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	a.mu.Lock()
	if a.lock == nil {
		a.mu.Unlock()
		return os.ErrClosed
	}
	if a.profile != nil {
		a.mu.Unlock()
		return errors.New("stop the running device agent before signing in")
	}
	if a.config.Account != "" {
		token, err := a.options.Credentials.Load(a.config.Instance)
		if err != nil {
			a.mu.Unlock()
			return err
		}
		if token != "" {
			a.mu.Unlock()
			return errors.New("sign out before signing in again")
		}
	}
	if a.cancelLogin != nil {
		a.mu.Unlock()
		return errors.New("device authorization is already in progress")
	}
	a.operations.Add(1)
	defer a.operations.Done()
	a.cancelLogin = cancel
	deviceID := a.config.Device
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.cancelLogin = nil
		a.mu.Unlock()
	}()
	if err := checkCloud(ctx, instance); err != nil {
		return err
	}
	redirect, code, verifier, err := authorize(ctx, instance, openBrowser)
	if err != nil {
		return err
	}
	token, account, err := exchange(ctx, instance, redirect, verifier, code, deviceID)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return a.saveLogin(configuration{Instance: instance, Account: account, Device: deviceID}, token)
}

// Commit the account directory before publishing its credential to a future Run.
func (a *Agent) saveLogin(next configuration, token string) error {
	if err := a.options.Credentials.Delete(next.Instance); err != nil {
		return err
	}
	if err := a.setConfig(next); err != nil {
		return err
	}
	if err := a.options.Credentials.Save(next.Instance, token); err != nil {
		return errors.Join(err, a.options.Credentials.Delete(next.Instance))
	}
	return nil
}

func (a *Agent) setConfig(next configuration) error {
	if err := writeJSON(a.configFile(), next); err != nil {
		return err
	}
	a.config = next
	return nil
}

func authorize(ctx context.Context, instance string, openBrowser func(string) error) (redirect, code, verifier string, err error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return "", "", "", err
	}
	state, verifier := randomKey(), randomKey()
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	redirect = "http://" + listener.Addr().String() + callbackPath
	type callback struct{ code, reason string }
	result := make(chan callback, 1)
	var received sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		code, reason := r.URL.Query().Get("code"), r.URL.Query().Get("error")
		if r.Host != listener.Addr().String() || r.URL.Query().Get("state") != state || (code == "" && reason == "") {
			http.Error(w, "Invalid device sign-in callback.", http.StatusBadRequest)
			return
		}
		accepted := false
		received.Do(func() {
			accepted = true
			_, _ = io.WriteString(w, "You can return to the device.")
			_ = http.NewResponseController(w).Flush()
			result <- callback{code, reason}
		})
		if !accepted {
			http.Error(w, "This sign-in callback was already received.", http.StatusConflict)
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()
	query := url.Values{"redirect_uri": {redirect}, "code_challenge": {challenge}, "state": {state}}
	if err := openBrowser(instance + "/desktop/authorize?" + query.Encode()); err != nil {
		return "", "", "", err
	}
	select {
	case response := <-result:
		if response.reason != "" {
			return "", "", "", errors.New("device authorization was declined")
		}
		return redirect, response.code, verifier, nil
	case <-ctx.Done():
		return "", "", "", ctx.Err()
	case err := <-errCh:
		return "", "", "", err
	}
}

func exchange(ctx context.Context, instance, redirect, verifier, code, deviceID string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{
		"redirect_uri": redirect, "code": code, "code_verifier": verifier,
		"device_id": deviceID, "platform": runtime.GOOS, "device_name": deviceName(),
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, instance+"/api/desktop/token", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return "", "", err
	}
	defer response.Body.Close()
	var result struct {
		Token string `json:"token"`
	}
	if response.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("device token exchange: %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&result); err != nil {
		return "", "", err
	}
	if result.Token == "" {
		return "", "", errors.New("missing device token in Cloud response")
	}
	account, err := cloudClient(instance).GetAccount(ctx, authorized(result.Token, &v1.GetAccountRequest{}))
	if err != nil {
		return "", "", err
	}
	if account.Msg.GetAccount().GetId() == "" {
		return "", "", errors.New("missing account ID in Cloud response")
	}
	return result.Token, account.Msg.GetAccount().GetId(), nil
}

// Logout stops local execution and revokes the Cloud session.
// A transient Cloud error leaves the credential available for another attempt.
func (a *Agent) Logout(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lock == nil {
		return os.ErrClosed
	}
	if a.cancelLogin != nil {
		a.cancelLogin()
	}
	if a.profile != nil {
		a.profile.cancel(context.Canceled)
	}
	if a.config.Account == "" {
		return nil
	}
	instance := a.config.Instance
	token, err := a.options.Credentials.Load(instance)
	if err != nil {
		return err
	}
	if token != "" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, err := cloudClient(instance).Logout(ctx, authorized(token, &v1.LogoutRequest{}))
		if err != nil && connect.CodeOf(err) != connect.CodeUnauthenticated {
			return err
		}
	}
	return a.clearSession()
}

func (a *Agent) clearSession() error {
	if a.config.Account == "" {
		return nil
	}
	if err := a.options.Credentials.Delete(a.config.Instance); err != nil {
		return err
	}
	next := a.config
	next.Account = ""
	return a.setConfig(next)
}

func checkCloud(ctx context.Context, instance string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, instance+"/api/desktop/status", nil)
	if err != nil {
		return err
	}
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var status struct{ Version int }
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&status) != nil || status.Version != appwire.DesktopVersion {
		return errors.New("unsupported device protocol version on Cloud")
	}
	return nil
}
