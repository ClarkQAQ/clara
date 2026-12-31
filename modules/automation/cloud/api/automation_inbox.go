package automationapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
)

func (s AutomationAPI) AutomationInbox(w http.ResponseWriter, r *http.Request) {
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
	if err := s.Agents.Automation.AuthorizeAutomationInbox(r.Context(), r.PathValue("id"), token); err != nil {
		if errors.Is(err, automations.ErrAutomationInboxUnauthorized) {
			fail(http.StatusUnauthorized, "unauthorized")
		} else if errors.Is(err, host.ErrPersonalAgent) {
			fail(http.StatusForbidden, "personal_agent_unavailable")
		} else {
			s.Log.ErrorContext(r.Context(), "automation inbox authorization failed", "error_type", endpoint.ErrorType(err))
			fail(http.StatusInternalServerError, "internal")
		}
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		fail(http.StatusUnsupportedMediaType, "unsupported_media_type")
		return
	}
	limit := int64(s.Blobs.Limits().InboxBytes)
	if r.ContentLength > limit {
		fail(http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}
	key := r.Header.Values("Idempotency-Key")
	if len(key) > 1 || (len(key) == 1 && key[0] == "") {
		fail(http.StatusBadRequest, "invalid_request")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			fail(http.StatusRequestEntityTooLarge, "payload_too_large")
		} else {
			fail(http.StatusBadRequest, "invalid_request")
		}
		return
	}
	id, err := s.Agents.Automation.ReceiveAutomationInbox(r.Context(), r.PathValue("id"), token, r.Header.Get("Idempotency-Key"), string(body))
	switch {
	case err == nil:
		writeInboxJSON(w, http.StatusAccepted, map[string]string{"id": id})
	case errors.Is(err, automations.ErrAutomationInboxUnauthorized):
		fail(http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, host.ErrPersonalAgent):
		fail(http.StatusForbidden, "personal_agent_unavailable")
	case errors.Is(err, automations.ErrAutomationPaused):
		fail(http.StatusConflict, "paused")
	case errors.Is(err, automations.ErrAutomationInboxConflict):
		fail(http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, host.ErrInvalid):
		fail(http.StatusBadRequest, "invalid_request")
	default:
		s.Log.ErrorContext(r.Context(), "automation inbox failed", "error_type", endpoint.ErrorType(err))
		fail(http.StatusInternalServerError, "internal")
	}
}

func writeInboxJSON(w http.ResponseWriter, status int, fields map[string]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(fields)
}
