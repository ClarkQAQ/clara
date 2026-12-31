package devicesapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"clara/internal/apperror"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/api"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
)

func (s DevicesAPI) ConnectDesktop(w http.ResponseWriter, r *http.Request) {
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
	if accountapi.WriteNostrAdmissionError(w, err) {
		return
	}
	if errors.Is(err, auth.ErrCredentials) {
		apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
		return
	}
	apperror.WriteHTTP(w, http.StatusServiceUnavailable, "desktop_unavailable", "Desktop authorization is unavailable")
}

func (s DevicesAPI) DesktopModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	login, err := s.Auth.DesktopSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		desktopHTTPAuthError(w, err)
		return
	}
	if s.Relay == nil {
		apperror.WriteHTTP(w, http.StatusServiceUnavailable, "catalog_error", "The model service is unavailable")
		return
	}
	if r.Method == http.MethodPost {
		s.Relay.ServeDesktopResponses(w, r, login.AccountID)
		return
	}
	models, fallback, err := s.Relay.Models(r.Context(), login.AccountID)
	if err != nil {
		apperror.WriteHTTP(w, http.StatusServiceUnavailable, "catalog_error", "Could not read the model catalog")
		return
	}
	catalog := appwire.CloudCatalog{DefaultAlias: fallback, Models: make([]appwire.CloudModel, 0, len(models))}
	limits := s.Auth.Settings.Limits()
	for _, m := range models {
		levels := m.Levels()
		effective := m.Limits.Effective()
		item := appwire.CloudModel{
			Limits: &appwire.CloudModelLimits{
				ModelRequestBytes: limits.ModelRequestBytes, ImageBytes: limits.ImageBytes, ImagePixels: int64(limits.ImagePixels),
				InputImages: effective.InputImages, ImageOutputPixels: int64(effective.ImageOutputPixels), ImageEdge: effective.ImageEdge,
			},
			Alias: m.ID, DisplayName: m.DisplayName, ContextWindow: m.ContextWindow,
			AllRequestsPrompt: m.AllRequestsPrompt, AgentPrompt: m.AgentPrompt,
			MaxOutputTokens: m.MaxOutput, Modalities: m.Modalities,
			Compaction:      new(appwire.CloudCompaction(limits.Compaction(m.Limits))),
			ReasoningLevels: make([]appwire.ReasoningLevel, 0, len(levels)),
			ReplayReasoning: m.ReplayReasoning(),
		}
		for _, level := range levels {
			item.ReasoningLevels = append(item.ReasoningLevels, appwire.ReasoningLevel(level))
		}
		catalog.Models = append(catalog.Models, item)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(catalog)
}
