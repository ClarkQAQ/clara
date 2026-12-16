package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/db/ent"
	"clara/internal/db/ent/desktopdevice"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var (
	desktopIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	errDesktopOffline = errors.New("desktop device is offline")
	errDesktopPending = errors.New("desktop request is already pending")
)

type desktopKey struct {
	account string
	device  string
}

type desktopHub struct {
	mu    sync.Mutex
	links map[desktopKey]*desktopLink
}

func (h *desktopHub) attach(key desktopKey, link *desktopLink) {
	h.mu.Lock()
	if h.links == nil {
		h.links = make(map[desktopKey]*desktopLink)
	}
	previous := h.links[key]
	h.links[key] = link
	h.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
}

func (h *desktopHub) detach(key desktopKey, link *desktopLink) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.links[key] != link {
		return false
	}
	delete(h.links, key)
	return true
}

func (h *desktopHub) lookup(key desktopKey) *desktopLink {
	h.mu.Lock()
	defer h.mu.Unlock()
	link := h.links[key]
	if link != nil && link.ctx.Err() == nil {
		return link
	}
	return nil
}

type desktopLink struct {
	ctx           context.Context
	cancel        context.CancelFunc
	conn          *websocket.Conn
	authorization string
	mu            sync.Mutex
	pending       map[string]chan appwire.DesktopEnvelope
}

func (l *desktopLink) read() {
	for l.ctx.Err() == nil {
		var response appwire.DesktopEnvelope
		if err := wsjson.Read(l.ctx, l.conn, &response); err != nil {
			return
		}
		if response.Version != appwire.DesktopVersion || !desktopIdentifier.MatchString(response.ID) ||
			response.Method != "" || (response.Error == nil) == (len(response.Result) == 0) {
			_ = l.conn.Close(websocket.StatusProtocolError, "Invalid desktop response")
			return
		}
		l.mu.Lock()
		if reply := l.pending[response.ID]; reply != nil {
			delete(l.pending, response.ID)
			reply <- response
		}
		l.mu.Unlock()
	}
}

func (l *desktopLink) call(ctx context.Context, request appwire.DesktopCall) (appwire.DesktopEnvelope, error) {
	if err := ctx.Err(); err != nil {
		return appwire.DesktopEnvelope{}, err
	}
	reply := make(chan appwire.DesktopEnvelope, 1)
	l.mu.Lock()
	if _, exists := l.pending[request.RequestID]; exists {
		l.mu.Unlock()
		return appwire.DesktopEnvelope{}, errDesktopPending
	}
	l.pending[request.RequestID] = reply
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.pending[request.RequestID] == reply {
			delete(l.pending, request.RequestID)
		}
		l.mu.Unlock()
	}()
	writeCtx, stop := context.WithTimeout(l.ctx, 5*time.Second)
	err := wsjson.Write(writeCtx, l.conn, appwire.DesktopEnvelope{
		Version: appwire.DesktopVersion, ID: request.RequestID, Method: request.Method, Params: request.Params,
	})
	stop()
	if err != nil {
		return appwire.DesktopEnvelope{}, errDesktopOffline
	}
	select {
	case response := <-reply:
		return response, nil
	case <-l.ctx.Done():
		return appwire.DesktopEnvelope{}, errDesktopOffline
	case <-ctx.Done():
		return appwire.DesktopEnvelope{}, ctx.Err()
	}
}

func (s *Server) connectDesktop(w http.ResponseWriter, r *http.Request) {
	authorization := r.Header.Get("Authorization")
	account, err := s.Auth.AuthenticateDesktop(r.Context(), authorization)
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	query := r.URL.Query()
	key := desktopKey{account: account.ID, device: query.Get("device_id")}
	name := strings.TrimSpace(query.Get("device_name"))
	if !desktopIdentifier.MatchString(key.device) || name == "" || len(name) > 256 ||
		!utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		apperror.WriteHTTP(w, http.StatusBadRequest, "desktop_device_invalid", "The desktop device is invalid")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(appwire.DesktopResultMaxBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if err := s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		now := time.Now().UnixMilli()
		return tx.DesktopDevice.Create().SetAccountID(key.account).SetDeviceID(key.device).SetName(name).SetLastSeenAt(now).
			OnConflictColumns(desktopdevice.FieldAccountID, desktopdevice.FieldDeviceID).SetName(name).SetLastSeenAt(now).Exec(ctx)
	}); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "Could not register the desktop device")
		return
	}
	link := &desktopLink{ctx: ctx, cancel: cancel, conn: conn, authorization: authorization, pending: make(map[string]chan appwire.DesktopEnvelope)}
	s.desktops.attach(key, link)
	defer s.disconnectDesktop(key, link)
	go s.monitorDesktop(link)
	link.read()
}

func (s *Server) disconnectDesktop(key desktopKey, link *desktopLink) {
	link.cancel()
	disconnected := time.Now().UnixMilli()
	if !s.desktops.detach(key, link) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(link.ctx), 2*time.Second)
	defer cancel()
	_ = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		return tx.DesktopDevice.Update().Where(desktopdevice.AccountIDEQ(key.account), desktopdevice.DeviceIDEQ(key.device),
			desktopdevice.LastSeenAtLT(disconnected)).SetLastSeenAt(disconnected).Exec(ctx)
	})
}

func (s *Server) monitorDesktop(link *desktopLink) {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-link.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(link.ctx, 5*time.Second)
			_, err := s.Auth.AuthenticateDesktop(ctx, link.authorization)
			if err == nil {
				err = link.conn.Ping(ctx)
			}
			cancel()
			if err != nil {
				link.cancel()
				return
			}
		}
	}
}

func (s *Server) listDesktopDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	rows, err := s.Auth.DB.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(account.ID)).
		Order(desktopdevice.ByName(), desktopdevice.ByDeviceID()).All(r.Context())
	if err != nil {
		apperror.WriteHTTP(w, http.StatusInternalServerError, "desktop_unavailable", "Desktop devices could not be listed")
		return
	}
	out := appwire.DesktopDevices{Devices: make([]appwire.DesktopDevice, 0, len(rows))}
	for _, row := range rows {
		out.Devices = append(out.Devices, appwire.DesktopDevice{
			ID: row.DeviceID, Name: row.Name, LastSeenAt: row.LastSeenAt,
			Online: s.desktops.lookup(desktopKey{account: account.ID, device: row.DeviceID}) != nil,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) callDesktop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	var request appwire.DesktopCall
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, appwire.DesktopRequestMaxBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "desktop_request_too_large", "The desktop request is too large")
		return
	}
	if err != nil || json.Unmarshal(body, &request) != nil || !desktopIdentifier.MatchString(request.DeviceID) ||
		!desktopIdentifier.MatchString(request.RequestID) || !desktopMethod(request.Method) || !bytes.HasPrefix(bytes.TrimSpace(request.Params), []byte("{")) {
		apperror.WriteHTTP(w, http.StatusBadRequest, "desktop_request_invalid", "The desktop request is invalid")
		return
	}
	link := s.desktops.lookup(desktopKey{account: account.ID, device: request.DeviceID})
	if link == nil {
		writeOfflineDesktop(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.Auth.AuthenticateDesktop(ctx, link.authorization); err != nil {
		if errors.Is(err, auth.ErrCredentials) {
			link.cancel()
			writeOfflineDesktop(w)
			return
		}
		desktopHTTPAuthError(w, err)
		return
	}
	response, err := link.call(ctx, request)
	switch {
	case errors.Is(err, errDesktopOffline):
		writeOfflineDesktop(w)
	case errors.Is(err, errDesktopPending):
		apperror.WriteHTTP(w, http.StatusConflict, "desktop_request_pending", "The desktop request is already pending")
	case errors.Is(err, context.DeadlineExceeded):
		apperror.WriteHTTP(w, http.StatusGatewayTimeout, "desktop_timeout", "The desktop device did not respond in time")
	case err != nil:
		return
	case response.Error != nil:
		code := response.Error.Code
		if !desktopIdentifier.MatchString(code) {
			code = "desktop_request_failed"
		}
		apperror.WriteHTTP(w, http.StatusUnprocessableEntity, code, response.Error.Message)
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response.Result)
	}
}

func desktopMethod(method string) bool {
	switch method {
	case "workspaces", "sessions", "create", "history", "task_history", "attachment_read", "send", "stop", "answer", "plan_mode", "discard_plan":
		return true
	default:
		return false
	}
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

func writeOfflineDesktop(w http.ResponseWriter) {
	apperror.WriteHTTP(w, http.StatusServiceUnavailable, "device_offline", "The desktop device is offline")
}
