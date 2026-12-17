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
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"clara/pkg/appwire"
)

const callbackPath = "/oauth/callback"

//go:embed authorize.html
var pageHTML string

var (
	page      = template.Must(template.New("authorize").Parse(pageHTML))
	cloudHTTP = &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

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

func renderPage(w http.ResponseWriter, instance, message, result string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, struct{ Instance, Error, Result string }{instance, message, result})
}

type grant struct {
	instance, verifier, state, code string
}

func (a *Agent) authorize(ctx context.Context, actions <-chan Action, openBrowser func(string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	origin := "http://" + listener.Addr().String()
	redirect := origin + callbackPath
	start := "/" + randomKey()
	instance := a.config.Instance
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+start, func(w http.ResponseWriter, r *http.Request) {
		renderPage(w, instance, "", "")
	})
	var mu sync.Mutex
	var pending grant
	mux.HandleFunc("POST "+start, func(w http.ResponseWriter, r *http.Request) {
		input := r.PostFormValue("instance")
		address, err := normalizeInstance(input)
		if err != nil {
			renderPage(w, input, "请输入有效的 Cloud 地址", "")
			return
		}
		if err := checkCloud(r.Context(), address); err != nil {
			renderPage(w, input, "无法连接到兼容的 Clara Cloud 实例", "")
			return
		}
		next := grant{instance: address, state: randomKey(), verifier: randomKey()}
		digest := sha256.Sum256([]byte(next.verifier))
		query := url.Values{"redirect_uri": {redirect}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "state": {next.state}}
		mu.Lock()
		pending = next
		mu.Unlock()
		http.Redirect(w, r, address+"/desktop/authorize?"+query.Encode(), http.StatusSeeOther)
	})
	grants := make(chan grant)
	finished := make(chan error, 1)
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		mu.Lock()
		if pending.state == "" || pending.state != query.Get("state") || (query.Get("code") == "" && query.Get("error") == "") {
			mu.Unlock()
			http.Error(w, "Invalid device sign-in callback.", http.StatusBadRequest)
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
				result = "授权失败，请从托盘重新授权"
			}
			renderPage(w, "", "", result)
		}
	})
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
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
	for {
		if err := openBrowser(origin + start); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-stopped:
			return err
		case action, ok := <-actions:
			if !ok || action != Authorize {
				return nil
			}
		case current := <-grants:
			if current.code != "" {
				var config configuration
				config, err = exchange(ctx, current, redirect, a.config.Device)
				if err == nil {
					err = a.save(config)
				}
			}
			finished <- err
			// Let the callback finish writing its response before closing the listener.
			drain, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			_ = server.Shutdown(drain)
			return err
		}
	}
}

func exchange(ctx context.Context, current grant, redirect, deviceID string) (configuration, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if name == "" {
		name = "Clara Device Agent"
	}
	body, _ := json.Marshal(map[string]string{
		"redirect_uri": redirect, "code": current.code, "code_verifier": current.verifier,
		"device_id": deviceID, "platform": runtime.GOOS, "device_name": name,
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, current.instance+"/api/desktop/token", bytes.NewReader(body))
	if err != nil {
		return configuration{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := cloudHTTP.Do(request)
	if err != nil {
		return configuration{}, err
	}
	defer response.Body.Close()
	var result struct {
		Token     string `json:"token"`
		AccountID string `json:"account_id"`
	}
	if response.StatusCode != http.StatusOK {
		return configuration{}, fmt.Errorf("device token exchange: %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&result); err != nil {
		return configuration{}, err
	}
	if result.Token == "" || result.AccountID == "" {
		return configuration{}, errors.New("missing account ID or token in Cloud response")
	}
	return configuration{Instance: current.instance, Device: deviceID, Account: result.AccountID, Token: result.Token}, nil
}

func revoke(ctx context.Context, config configuration) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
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
	if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("device logout: %s", response.Status)
	}
	return nil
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
