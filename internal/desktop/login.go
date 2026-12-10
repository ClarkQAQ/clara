package desktop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
)

const callbackPath = "/oauth/callback"

type loginAttempt struct {
	cancel context.CancelFunc
}

func (a *Application) beginLogin(requestCtx context.Context, input string) error {
	instance, err := normalizeInstance(input)
	if err != nil {
		return fail(http.StatusBadRequest, "invalid_instance", err.Error())
	}
	if err := checkCloudDesktop(requestCtx, instance); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return err
	}
	attempt := &loginAttempt{cancel: cancel}
	a.mu.Lock()
	if a.profile != nil {
		a.mu.Unlock()
		cancel()
		_ = listener.Close()
		return fail(http.StatusConflict, "already_authenticated", "Sign out before changing Cloud instances")
	}
	if a.login != nil {
		a.login.cancel()
	}
	a.login, a.loginError = attempt, ""
	deviceID := a.config.Device
	a.mu.Unlock()

	state, verifier := randomKey(), randomKey()
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	redirect := "http://" + listener.Addr().String() + callbackPath
	type callback struct{ code, reason string }
	result := make(chan callback, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		code, reason := r.URL.Query().Get("code"), r.URL.Query().Get("error")
		if r.Host != listener.Addr().String() || r.URL.Query().Get("state") != state || (code == "" && reason == "") {
			http.Error(w, "Invalid Desktop sign-in callback.", http.StatusBadRequest)
			return
		}
		select {
		case result <- callback{code, reason}:
			_, _ = io.WriteString(w, "请返回 Clara Desktop。")
		default:
			http.Error(w, "This sign-in callback was already received.", http.StatusConflict)
		}
	})
	callbackServer := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = callbackServer.Serve(listener) }()
	go func() {
		defer cancel()
		defer callbackServer.Close()
		var loginError string
		select {
		case response := <-result:
			if response.reason != "" {
				loginError = "login_cancelled"
			} else {
				loginError = a.exchangeLogin(ctx, attempt, instance, redirect, verifier, response.code, deviceID)
			}
		case <-ctx.Done():
			loginError = "login_timeout"
		}
		a.finishLogin(attempt, loginError)
	}()
	query := url.Values{"redirect_uri": {redirect}, "code_challenge": {challenge}, "state": {state}}
	if a.options.OpenBrowser == nil {
		a.finishLogin(attempt, "browser_unavailable")
		cancel()
		return errors.New("system browser is unavailable")
	}
	if err := a.options.OpenBrowser(instance + "/desktop/authorize?" + query.Encode()); err != nil {
		a.finishLogin(attempt, "browser_unavailable")
		cancel()
		return err
	}
	return nil
}

func (a *Application) finishLogin(attempt *loginAttempt, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login == attempt {
		a.login, a.loginError = nil, reason
	}
}

func (a *Application) exchangeLogin(ctx context.Context, attempt *loginAttempt, instance, redirect, verifier, code, deviceID string) string {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{
		"redirect_uri": redirect, "code": code, "code_verifier": verifier,
		"device_id": deviceID, "platform": runtime.GOOS, "device_name": deviceName(),
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, instance+"/api/desktop/token", bytes.NewReader(body))
	if err != nil {
		return "login_failed"
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return "cloud_unavailable"
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return "cloud_upgrade_required"
	}
	var result struct {
		Token string `json:"token"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&result) != nil || result.Token == "" {
		return "login_failed"
	}
	account, err := cloudClient(instance).GetAccount(ctx, authorized(result.Token, &v1.GetAccountRequest{}))
	if err != nil || account.Msg.GetAccount().GetId() == "" {
		return "login_failed"
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login != attempt || ctx.Err() != nil {
		return "login_cancelled"
	}
	if err := a.options.Credentials.Save(instance, result.Token); err != nil {
		slog.Warn("Could not save Desktop session", "error", err)
		return "credential_store"
	}
	next := a.config
	next.Instance, next.Account = instance, account.Msg.GetAccount().GetId()
	if err := a.activate(next.Instance, next.Account, result.Token); err != nil {
		_ = a.options.Credentials.Delete(instance)
		return "local_storage"
	}
	if err := writeJSON(a.configFile(), next); err != nil {
		active := a.profile
		a.profile = nil
		active.close()
		_ = a.options.Credentials.Delete(instance)
		return "local_storage"
	}
	a.config = next
	a.profile.start(a.origin)
	return ""
}

func (a *Application) logout(ctx context.Context) error {
	a.mu.Lock()
	active := a.profile
	if active != nil {
		if err := a.options.Credentials.Delete(a.config.Instance); err != nil {
			a.mu.Unlock()
			return err
		}
		a.profile = nil
	}
	if a.login != nil {
		a.login.cancel()
		a.login = nil
	}
	a.loginError = ""
	a.mu.Unlock()
	if active == nil {
		return nil
	}
	active.close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = cloudClient(active.instance).Logout(ctx, authorized(active.token, &v1.LogoutRequest{}))
	return nil
}

func checkCloudDesktop(ctx context.Context, instance string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, instance+"/api/desktop/status", nil)
	if err != nil {
		return err
	}
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return fail(http.StatusBadGateway, "cloud_unavailable", "Clara Cloud is unavailable")
	}
	defer response.Body.Close()
	var status struct{ Version int }
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4<<10)).Decode(&status) != nil || status.Version != 1 {
		return fail(http.StatusConflict, "cloud_upgrade_required", "Upgrade Clara Cloud to use Clara Desktop")
	}
	return nil
}
