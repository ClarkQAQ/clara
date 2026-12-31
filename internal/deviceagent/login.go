package deviceagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/util/httputil"
)

const callbackPath = "/oauth/callback"

//go:embed authorize.html
var pageHTML string

var (
	page      = template.Must(template.New("authorize").Parse(pageHTML))
	cloudHTTP = &http.Client{
		Transport:     httputil.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

func NormalizeInstance(input string) (string, error) {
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

type loginPage struct {
	Instance, Error, Result string
	DeviceCode              bool
	Link                    LoginLink
}

func (data loginPage) render(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, data)
}

type grant struct {
	instance, verifier, state, code, redirect string
	device                                    *deviceGrant
}

// Login serializes authorization across processes. Switching instances preserves
// the previous login until the new session has been saved.
func Login(ctx context.Context, home string, options LoginOptions) (Session, error) {
	lock, waited, err := lockSession(ctx, home)
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	current, err := ReadSession(home)
	if err != nil {
		return Session{}, err
	}
	instance := options.Instance
	if instance == "" {
		instance = current.Instance
	} else if instance, err = NormalizeInstance(instance); err != nil {
		return Session{}, err
	}
	method := options.Method
	if method == "" {
		method = RecommendedMethod()
	} else if method != Browser && method != DeviceCode {
		return Session{}, fmt.Errorf("unknown Cloud login method %q (use browser or device-code)", method)
	}
	if !waited && options.Prompt != nil && (options.Edit || current.Token == "" || instance != current.Instance) {
		instance, method, err = options.Prompt(ctx, instance, method)
		if err != nil {
			return Session{}, err
		}
		if instance, err = NormalizeInstance(instance); err != nil {
			return Session{}, err
		}
	}
	if current.Token != "" && current.Instance == instance {
		return current, nil
	}
	if waited {
		return Session{}, errors.New("another process did not complete the requested Cloud sign-in")
	}
	if !options.LocalPage && instance == "" {
		return Session{}, errors.New("missing Cloud address, run clara-code login <CLOUD_ORIGIN> on the same host")
	}
	if current.Device == "" {
		current.Device = randomKey()
	}
	ctx, cancel := context.WithTimeout(ctx, timeouts(ctx).Login)
	defer cancel()
	var next Session
	if options.LocalPage || method == Browser {
		next, err = authorize(ctx, home, current.Device, instance, options)
	} else {
		g, startErr := startDeviceGrant(ctx, instance)
		if startErr != nil {
			return Session{}, startErr
		}
		if options.Show != nil {
			options.Show(g.link)
		}
		next, err = completeLogin(ctx, home, current.Device, grant{instance: instance, device: &g})
	}
	if err != nil {
		return Session{}, err
	}
	if current.Token != "" {
		if err := revoke(ctx, current); err != nil {
			slog.Warn("Could not revoke the previous Cloud session", "error", err)
		}
	}
	return next, nil
}

func completeLogin(ctx context.Context, home, device string, current grant) (Session, error) {
	var session Session
	var err error
	switch {
	case current.device != nil:
		session, err = pollDeviceGrant(ctx, current.instance, device, *current.device)
	case current.code == "":
		err = errors.New("sign-in canceled")
	default:
		session, err = exchange(ctx, current, device)
	}
	if err != nil {
		return Session{}, err
	}
	if err = saveSession(ctx, home, session); err != nil {
		return Session{}, errors.Join(err, revoke(context.WithoutCancel(ctx), session))
	}
	return session, nil
}

func OpenBrowser(ctx context.Context, address string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", address)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", address)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", address)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func authorize(ctx context.Context, home, device, instance string, options LoginOptions) (Session, error) {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return Session{}, err
	}
	defer listener.Close()
	origin := "http://" + listener.Addr().String()
	redirect := origin + callbackPath
	start := "/" + randomKey()
	address := origin + start
	mux := http.NewServeMux()
	var mu sync.Mutex
	var pending grant
	begin := func(instance string) string {
		next := grant{instance: instance, redirect: redirect, state: randomKey(), verifier: randomKey()}
		digest := sha256.Sum256([]byte(next.verifier))
		query := url.Values{"redirect_uri": {redirect}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "state": {next.state}}
		mu.Lock()
		pending = next
		mu.Unlock()
		return instance + "/desktop/authorize?" + query.Encode()
	}
	grants := make(chan grant, 1)
	if !options.LocalPage {
		if err := checkCloud(ctx, instance); err != nil {
			return Session{}, err
		}
		target := begin(instance)
		mux.HandleFunc("GET "+start, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target, http.StatusSeeOther)
		})
	} else {
		mux.HandleFunc("GET "+start, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			if pending.device != nil {
				loginPage{Link: pending.device.link}.render(w)
				return
			}
			loginPage{Instance: instance, DeviceCode: options.Method == DeviceCode}.render(w)
		})
		mux.HandleFunc("POST "+start, func(w http.ResponseWriter, r *http.Request) {
			form := loginPage{Instance: r.PostFormValue("instance"), DeviceCode: r.PostFormValue("method") == DeviceCode}
			instance, err := NormalizeInstance(form.Instance)
			if err != nil {
				form.Error = "请输入有效的 Cloud 地址"
				form.render(w)
				return
			}
			if form.DeviceCode {
				mu.Lock()
				defer mu.Unlock()
				if pending.device == nil {
					g, err := startDeviceGrant(r.Context(), instance)
					if err != nil {
						form.Error = "无法申请设备码"
						form.render(w)
						return
					}
					pending = grant{instance: instance, device: &g}
					select {
					case grants <- pending:
					case <-ctx.Done():
						return
					}
				}
				loginPage{Link: pending.device.link}.render(w)
				return
			}
			if err := checkCloud(r.Context(), instance); err != nil {
				form.Error = "无法连接到兼容的 Clara Cloud 实例"
				form.render(w)
				return
			}
			http.Redirect(w, r, begin(instance), http.StatusSeeOther)
		})
	}
	finished := make(chan error, 1)
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		mu.Lock()
		if pending.state == "" || pending.state != query.Get("state") || (query.Get("code") == "" && query.Get("error") == "") {
			mu.Unlock()
			http.Error(w, "Invalid Clara Code sign-in callback.", http.StatusBadRequest)
			return
		}
		current := pending
		pending = grant{}
		mu.Unlock()
		if query.Get("error") == "" {
			current.code = query.Get("code")
		}
		select {
		case <-ctx.Done():
			return
		case grants <- current:
		}
		select {
		case <-ctx.Done():
			return
		case err := <-finished:
			result := "授权成功"
			if current.code == "" {
				result = "已取消授权"
			} else if err != nil {
				result = "授权失败，请重新登录"
			}
			loginPage{Result: result}.render(w)
		}
	})
	server := &http.Server{
		ReadHeaderTimeout: RequestTimeout(ctx),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Host != listener.Addr().String() {
				http.Error(w, "Invalid host.", http.StatusBadRequest)
				return
			}
			mux.ServeHTTP(w, r)
		}),
	}
	defer server.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	if err := OpenBrowser(ctx, address); err != nil && options.Show == nil {
		return Session{}, err
	}
	if options.Show != nil {
		options.Show(LoginLink{URL: address})
	}
	select {
	case <-ctx.Done():
		return Session{}, ctx.Err()
	case err := <-stopped:
		return Session{}, err
	case current := <-grants:
		session, err := completeLogin(ctx, home, device, current)
		finished <- err
		// Let the callback finish writing its response before closing the listener.
		drain, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		_ = server.Shutdown(drain)
		return session, err
	}
}

func exchange(ctx context.Context, current grant, deviceID string) (Session, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout(ctx))
	defer cancel()
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if name == "" {
		name = "Clara Code"
	}
	fields := map[string]string{"device_id": deviceID, "platform": runtime.GOOS, "device_name": name}
	if current.device != nil {
		fields["device_code"] = current.device.code
	} else {
		fields["redirect_uri"], fields["code"], fields["code_verifier"] = current.redirect, current.code, current.verifier
	}
	body, _ := json.Marshal(fields)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, current.instance+"/api/desktop/token", bytes.NewReader(body))
	if err != nil {
		return Session{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := cloudHTTP.Do(request)
	if err != nil {
		if current.device != nil {
			return Session{}, errUnavailable
		}
		return Session{}, err
	}
	defer response.Body.Close()
	var result struct {
		Token     string `json:"token"`
		AccountID string `json:"account_id"`
	}
	if response.StatusCode != http.StatusOK {
		if current.device != nil {
			return Session{}, deviceExchangeError(response)
		}
		return Session{}, fmt.Errorf("token exchange failed: %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&result); err != nil {
		return Session{}, err
	}
	if result.Token == "" || result.AccountID == "" {
		return Session{}, errors.New("missing account ID or token in Cloud response")
	}
	return Session{Instance: current.instance, Device: deviceID, Account: result.AccountID, Token: result.Token}, nil
}

func revoke(ctx context.Context, config Session) error {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout(ctx))
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.Instance+"/api/desktop/logout", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+config.Token)
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNoContent ||
		response.StatusCode == http.StatusUnauthorized && response.Header.Get("Clara-Error-Code") == "credentials_invalid" {
		return nil
	}
	return fmt.Errorf("logout failed: %s", response.Status)
}

func checkCloud(ctx context.Context, instance string) error {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout(ctx))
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
