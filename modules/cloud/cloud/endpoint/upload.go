package endpoint

import (
	"net/http"

	"clara/internal/transport"
)

func (s *Context) UploadRequest(w http.ResponseWriter, r *http.Request) *http.Request {
	return transport.UploadRequest(w, r, s.Auth.Settings.Limits().UploadIdleTimeout, s.Log)
}
