package desktop

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
)

func newFrontendDevProxy(rawURL string) (http.Handler, error) {
	if rawURL == "" {
		return nil, nil
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Hostname() == "" || target.User != nil ||
		(target.Scheme != "http" && target.Scheme != "https") {
		return nil, fmt.Errorf("invalid frontend development server URL")
	}
	return &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.Header.Del("Cookie")
			request.Out.Header.Del("Authorization")
			if isPage(request.In.URL.Path) {
				request.Out.Header.Set("Accept-Encoding", "identity")
				request.Out.Header.Del("If-Modified-Since")
				request.Out.Header.Del("If-None-Match")
			}
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
			if response.StatusCode != http.StatusOK || mediaType != "text/html" || !isPage(response.Request.URL.Path) {
				return nil
			}
			response.Header.Set("Cache-Control", "no-store")
			response.Header.Del("ETag")
			response.Header.Del("Last-Modified")
			if response.Request.Method == http.MethodHead {
				response.Header.Del("Content-Length")
				response.ContentLength = -1
				return nil
			}
			if coding := response.Header.Get("Content-Encoding"); coding != "" && coding != "identity" {
				return fmt.Errorf("unexpected frontend development page content encoding %q", coding)
			}
			body, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if err != nil {
				return err
			}
			body = injectDesktopMarker(body)
			response.Body = io.NopCloser(bytes.NewReader(body))
			response.ContentLength = int64(len(body))
			response.Header.Set("Content-Length", strconv.Itoa(len(body)))
			return nil
		},
	}, nil
}
