package desktop

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/pkg/appwire"
	"clara/web"
)

const localCookie = "clara_desktop"

type requestError struct {
	Status  int
	Code    string
	Message string
}

func (e *requestError) Error() string { return e.Message }
func fail(status int, code, message string) error {
	return &requestError{status, code, message}
}

var (
	errSignedOut = fail(http.StatusUnauthorized, "unauthenticated", "Sign in to Clara Cloud")
	errInvalid   = fail(http.StatusBadRequest, "invalid_request", "Invalid Desktop request")
)

func respond(w http.ResponseWriter, value any, err error) {
	if err != nil {
		var request *requestError
		if errors.As(err, &request) {
			apperror.WriteHTTP(w, request.Status, request.Code, request.Message)
		} else {
			apperror.WriteHTTP(w, http.StatusInternalServerError, "desktop_error", err.Error())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if value == nil {
		value = struct{}{}
	}
	_ = json.NewEncoder(w).Encode(value)
}

func decode(w http.ResponseWriter, r *http.Request, value any, limit int64) error {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		return errInvalid
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errInvalid
	}
	return nil
}

func (a *Application) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if "http://"+r.Host != a.origin {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/desktop-model/") {
		a.serveModel(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/" && equalSecret(r.URL.Query().Get("desktop"), a.launchKey) {
		http.SetCookie(w, &http.Cookie{Name: localCookie, Value: a.uiKey, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	active, session := a.cloudSession()
	cookie, err := r.Cookie(localCookie)
	if err != nil || !equalSecret(cookie.Value, a.uiKey) {
		if active != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && signedDownload(r.URL.Path) {
			a.proxy(w, r, active, r.URL.Path)
			return
		}
		http.NotFound(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != a.origin {
		http.NotFound(w, r)
		return
	}
	if active == nil && r.Method == http.MethodGet && r.URL.Path == apipath.Prefix+"/health" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Clara-Status", "ok")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if active == nil {
			respond(w, nil, errSignedOut)
		} else {
			a.proxy(w, r, active, r.URL.Path)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/desktop/") {
		a.serveDesktop(w, r, active, session)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if a.frontendDev != nil {
			a.frontendDev.ServeHTTP(w, r)
			return
		}
		if isPage(r.URL.Path) {
			index, err := web.Assets().Open("index.html")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer index.Close()
			body, err := io.ReadAll(index)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(injectDesktopMarker(body))
			return
		}
		http.FileServerFS(web.Assets()).ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func injectDesktopMarker(body []byte) []byte {
	return bytes.Replace(body, []byte("<head>"), []byte("<head><script>window.__CLARA_DESKTOP__=true</script>"), 1)
}

func equalSecret(value, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(value), []byte(expected)) == 1
}

func signedDownload(path string) bool {
	return strings.HasPrefix(path, "/api/library/download/") || strings.HasPrefix(path, "/api/admin/request-logs/export/")
}

func isPage(path string) bool {
	parts := strings.Split(path, "/")
	for _, page := range web.PageRoutes() {
		segments := strings.Split(page, "/")
		if len(parts) != len(segments) {
			continue
		}
		match := true
		for i, segment := range segments {
			if segment != parts[i] && !(strings.HasPrefix(segment, ":") && parts[i] != "") {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func (a *Application) proxy(w http.ResponseWriter, r *http.Request, active *profile, path string) {
	proxy := httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(active.cloud)
			if path != r.URL.Path {
				request.Out.URL.Path, request.Out.URL.RawPath = path, ""
			}
			request.Out.Header.Del("Cookie")
			request.Out.Header.Del("Origin")
			request.Out.Header.Del("Referer")
			request.Out.Header.Set("Authorization", "Bearer "+active.token)
			request.Out.Header.Set(apipath.TransferModeHeader, "relay")
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			if response.StatusCode == http.StatusUnauthorized && path == "/api/rpc/cloud.v1.CloudService/GetAccount" {
				go a.expire(active)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			apperror.WriteHTTP(w, http.StatusBadGateway, "cloud_unavailable", "Clara Cloud is unavailable")
		},
		FlushInterval: -1,
	}
	proxy.ServeHTTP(w, r)
}

func (a *Application) serveModel(w http.ResponseWriter, r *http.Request) {
	active, _ := a.cloudSession()
	if active == nil || !equalSecret(r.Header.Get("Authorization"), "Bearer "+active.modelKey) {
		respond(w, nil, errSignedOut)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/desktop-model")
	if r.Method != http.MethodPost || (path != "/v1/responses" && path != "/v1/responses/compact") {
		http.NotFound(w, r)
		return
	}
	a.proxy(w, r, active, "/api/desktop/models"+path)
}

func (a *Application) serveDesktop(w http.ResponseWriter, r *http.Request, active *profile, session status) {
	if r.Method == http.MethodGet && r.URL.Path == "/desktop/status" {
		respond(w, session, nil)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	switch r.URL.Path {
	case "/desktop/status":
		respond(w, session, nil)
	case "/desktop/login":
		var input struct{ Instance string }
		err := decode(w, r, &input, 4<<10)
		if err == nil {
			err = a.beginLogin(r.Context(), input.Instance)
		}
		respond(w, nil, err)
	case "/desktop/logout":
		respond(w, nil, a.logout(r.Context()))
	case "/desktop/preferences":
		var input struct {
			MenuBar    *bool  `json:"menuBar"`
			Background *bool  `json:"background"`
			Location   string `json:"location"`
		}
		if err := decode(w, r, &input, 4<<10); err != nil {
			respond(w, nil, err)
			return
		}
		a.mu.Lock()
		next := a.config
		if input.MenuBar != nil {
			next.MenuBar = *input.MenuBar
		}
		if input.Background != nil {
			next.Background = *input.Background
		}
		if input.Location == "cloud" || input.Location == "native" {
			next.Location = input.Location
		}
		err := writeJSON(a.configFile(), next)
		if err == nil {
			a.config = next
		}
		a.mu.Unlock()
		if err == nil && a.options.PreferencesChanged != nil {
			a.options.PreferencesChanged(next.Preferences)
		}
		respond(w, next.Preferences, err)
	default:
		if active == nil {
			respond(w, nil, errSignedOut)
			return
		}
		a.serveProfile(w, r, active)
	}
}

func (a *Application) serveProfile(w http.ResponseWriter, r *http.Request, active *profile) {
	switch r.URL.Path {
	case "/desktop/browser":
		var input struct{ URL string }
		err := decode(w, r, &input, 16<<10)
		if err == nil {
			var target *url.URL
			target, err = active.cloud.Parse(input.URL)
			if err != nil || target.Scheme != active.cloud.Scheme || target.Host != active.cloud.Host || target.User != nil || a.options.OpenBrowser == nil {
				err = errInvalid
			} else {
				err = a.options.OpenBrowser(target.String())
			}
		}
		respond(w, nil, err)
	case "/desktop/folder":
		if a.options.ChooseFolder == nil {
			respond(w, nil, errors.New("folder dialog unavailable"))
			return
		}
		path, err := a.options.ChooseFolder()
		if err != nil || path == "" {
			respond(w, nil, err)
			return
		}
		folder, err := active.addFolder(path)
		respond(w, folder, err)
	case "/desktop/share":
		var input struct {
			Path    string
			Enabled bool
		}
		err := decode(w, r, &input, 16<<10)
		if err == nil {
			err = active.shareFolder(input.Path, input.Enabled)
		}
		respond(w, nil, err)
	case "/desktop/call":
		var input appwire.DesktopCall
		if err := decode(w, r, &input, 32<<20); err != nil {
			respond(w, nil, err)
			return
		}
		result, err := active.call(r.Context(), input.RequestID, input.Method, input.Params, false)
		respond(w, result, err)
	default:
		http.NotFound(w, r)
	}
}
