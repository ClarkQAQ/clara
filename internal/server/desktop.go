package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
)

func (s *Server) connectDesktop(w http.ResponseWriter, r *http.Request) {
	header := r.Header.Get("Authorization")
	login, err := s.Auth.DesktopSession(r.Context(), header)
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	if r.URL.Query().Get("version") != strconv.Itoa(appwire.DesktopVersion) || login.ClientID == "" || login.DeviceName == "" {
		apperror.WriteHTTP(w, http.StatusBadRequest, "desktop_device_invalid", "Invalid device or incompatible device protocol")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	s.Devices.ServeDesktop(r.Context(), login, conn, func(ctx context.Context) error {
		_, err := s.Auth.DesktopSession(ctx, header)
		return err
	})
}

func desktopHTTPAuthError(w http.ResponseWriter, err error) {
	if writeNostrAdmissionError(w, err) {
		return
	}
	if errors.Is(err, auth.ErrCredentials) {
		apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
		return
	}
	apperror.WriteHTTP(w, http.StatusServiceUnavailable, "desktop_unavailable", "Desktop authorization is unavailable")
}
