package relay

import (
	"net/http"
)

// Converter exposes the existing protocol conversion to callers that manage routing.
// The caller resolves continuation IDs before handing the request to the converter.
type Converter struct{ MaxRequestBodyBytes int }

func (c Converter) ServeHTTP(w http.ResponseWriter, r *http.Request, alias string, upstream Upstream) {
	handler := Handler{
		config: Config{MaxRequestBodyBytes: c.MaxRequestBodyBytes, Upstreams: map[string]Upstream{alias: upstream}, Default: alias, StrictModels: true},
	}
	switch r.URL.Path {
	case "/v1/responses", "/v1/responses/compact":
		handler.handleResponses(w, r, nil)
	case "/v1/chat/completions":
		handler.handleCompletions(w, r)
	default:
		http.NotFound(w, r)
	}
}
