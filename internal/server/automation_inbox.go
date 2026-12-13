package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"clara/internal/agent"
)

func (s *Server) automationInbox(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, code string) {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		writeInboxJSON(w, status, map[string]string{"error": code})
	}
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t") {
		fail(http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := s.Agents.AuthorizeAutomationInbox(r.Context(), r.PathValue("id"), token); err != nil {
		if errors.Is(err, agent.ErrAutomationInboxUnauthorized) {
			fail(http.StatusUnauthorized, "unauthorized")
		} else if errors.Is(err, agent.ErrPersonalAgent) {
			fail(http.StatusForbidden, "personal_agent_unavailable")
		} else {
			s.Log.ErrorContext(r.Context(), "automation inbox authorization failed", "error_type", errorType(err))
			fail(http.StatusInternalServerError, "internal")
		}
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		fail(http.StatusUnsupportedMediaType, "unsupported_media_type")
		return
	}
	if r.ContentLength > agent.AutomationInboxMaxBytes {
		fail(http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}
	key := r.Header.Values("Idempotency-Key")
	if len(key) > 1 || (len(key) == 1 && key[0] == "") {
		fail(http.StatusBadRequest, "invalid_request")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, agent.AutomationInboxMaxBytes))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			fail(http.StatusRequestEntityTooLarge, "payload_too_large")
		} else {
			fail(http.StatusBadRequest, "invalid_request")
		}
		return
	}
	id, err := s.Agents.ReceiveAutomationInbox(r.Context(), r.PathValue("id"), token, r.Header.Get("Idempotency-Key"), string(body))
	switch {
	case err == nil:
		writeInboxJSON(w, http.StatusAccepted, map[string]string{"id": id})
	case errors.Is(err, agent.ErrAutomationInboxUnauthorized):
		fail(http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, agent.ErrPersonalAgent):
		fail(http.StatusForbidden, "personal_agent_unavailable")
	case errors.Is(err, agent.ErrAutomationPaused):
		fail(http.StatusConflict, "paused")
	case errors.Is(err, agent.ErrAutomationInboxConflict):
		fail(http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, agent.ErrInvalid):
		fail(http.StatusBadRequest, "invalid_request")
	default:
		s.Log.ErrorContext(r.Context(), "automation inbox failed", "error_type", errorType(err))
		fail(http.StatusInternalServerError, "internal")
	}
}

func writeInboxJSON(w http.ResponseWriter, status int, fields map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(fields)
}
