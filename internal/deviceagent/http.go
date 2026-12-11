package deviceagent

import (
	"crypto/subtle"
	"net/http"
	"net/http/httputil"

	"clara/internal/apperror"
)

type requestError struct {
	Code    string
	Message string
}

func (e *requestError) Error() string { return e.Message }
func fail(code, message string) error {
	return &requestError{Code: code, Message: message}
}

var (
	// ErrSignedOut indicates that the account must authorize the device.
	ErrSignedOut = fail("unauthenticated", "Sign in to Clara Cloud")
	errInvalid   = fail("invalid_request", "Invalid device request")
)

func (p *profile) serveModel(w http.ResponseWriter, r *http.Request) {
	if "http://"+r.Host != p.origin || r.Method != http.MethodPost || (r.URL.Path != "/v1/responses" && r.URL.Path != "/v1/responses/compact") {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+p.modelKey)) != 1 {
		apperror.WriteHTTP(w, http.StatusUnauthorized, "unauthenticated", "Invalid device model credential")
		return
	}
	proxy := httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(p.cloud)
			request.Out.URL.Path = "/api/desktop/models" + r.URL.Path
			request.Out.URL.RawPath = ""
			request.Out.Header.Del("Cookie")
			request.Out.Header.Del("Origin")
			request.Out.Header.Del("Referer")
			request.Out.Header.Set("Authorization", "Bearer "+p.token)
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			apperror.WriteHTTP(w, http.StatusBadGateway, "cloud_unavailable", "Clara Cloud is unavailable")
		},
		FlushInterval: -1,
	}
	proxy.ServeHTTP(w, r)
}
