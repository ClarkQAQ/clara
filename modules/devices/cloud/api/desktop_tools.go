package devicesapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"clara/internal/apperror"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/appwire"
)

func (s DevicesAPI) DesktopTools(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	login, err := s.Auth.DesktopSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	if s.Agents == nil || s.Agents.ToolChannels == nil {
		apperror.WriteHTTP(w, http.StatusServiceUnavailable, "tools_unavailable", "The tool service is unavailable")
		return
	}
	var response any
	if r.Method == http.MethodGet {
		response, err = s.Agents.Media.Tools(r.Context(), login.AccountID)
	} else {
		var call appwire.ChannelCall
		name, binding := r.Header.Get(appwire.ToolNameHeader), r.Header.Get(appwire.ToolBindingHeader)
		ctx := r.Context()
		if name != "" {
			catalog, catalogErr := s.Agents.Media.Tools(ctx, login.AccountID)
			if catalogErr != nil {
				err = catalogErr
			} else if timeout := catalog.Timeout(name, binding); timeout > 0 {
				deadline := time.Now().Add(timeout)
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, deadline)
				defer cancel()
				controller := http.NewResponseController(w)
				if controller.SetReadDeadline(deadline) == nil {
					defer controller.SetReadDeadline(time.Time{})
				}
				if controller.SetWriteDeadline(deadline) == nil {
					defer controller.SetWriteDeadline(time.Time{})
				}
			} else {
				err = toolchannel.ErrUnavailable
			}
		}
		if err == nil && (json.NewDecoder(r.Body).Decode(&call) != nil || name != "" && (call.Name != name || call.Binding != binding)) {
			err = host.ErrInvalid
		} else if err == nil {
			response, err = s.Agents.Media.Call(ctx, login.AccountID, call)
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, host.ErrInvalid):
			apperror.WriteHTTP(w, http.StatusBadRequest, "tool_input_invalid", "Invalid tool input")
		case errors.Is(err, toolchannel.ErrUnavailable), errors.Is(err, toolchannel.ErrChanged):
			apperror.WriteHTTP(w, http.StatusConflict, "tool_channel_changed", "Tool unavailable or changed. Refresh the Cloud catalog.")
		default:
			if detail, ok := apperror.Details(err); ok {
				apperror.WriteHTTP(w, http.StatusBadGateway, detail.Reason, err.Error())
			} else {
				apperror.WriteHTTP(w, http.StatusBadGateway, "tool_request_failed", "Cloud tool request failed")
			}
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}
