package devicesapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"clara/internal/apperror"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/api"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/pkg/appwire"
	"clara/pkg/util/weborigin"
)

func (s DevicesAPI) DesktopAuthorize(w http.ResponseWriter, r *http.Request) {
	var request struct {
		RedirectURI   string `json:"redirect_uri"`
		CodeChallenge string `json:"code_challenge"`
	}
	if !readDesktopAuth(w, r, &request) {
		return
	}
	code, err := s.Auth.AuthorizeDesktop(r.Context(), r.Header.Get("Authorization"), request.RedirectURI, request.CodeChallenge)
	s.writeDesktopAuth(w, r, map[string]string{"code": code}, err)
}

func (s DevicesAPI) StartDeviceGrant(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grant, err := s.Auth.StartDeviceGrant(r.Context())
	if err != nil {
		s.writeDesktopAuth(w, r, nil, err)
		return
	}
	uri := weborigin.FromRequest(r) + "/desktop/authorize?device=1"
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(appwire.DeviceAuthorization{
		DeviceCode: grant.DeviceCode, UserCode: grant.UserCode,
		VerificationURI: uri, VerificationURIComplete: uri + "&user_code=" + grant.UserCode,
		ExpiresIn: int(grant.Lifetime.Seconds()), Interval: 5,
	})
}

func (s DevicesAPI) DecideDeviceGrant(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Code    string `json:"user_code"`
		Approve *bool  `json:"approve"`
	}
	if !readDesktopAuth(w, r, &request) {
		return
	}
	if request.Approve == nil || request.Code == "" {
		s.writeDesktopAuth(w, r, nil, auth.ErrDesktopLoginRequest)
		return
	}
	err := s.Auth.DecideDeviceGrant(r.Context(), r.Header.Get("Authorization"), request.Code, *request.Approve)
	s.writeDesktopAuth(w, r, nil, err)
}

func (s DevicesAPI) DesktopToken(w http.ResponseWriter, r *http.Request) {
	var request struct {
		RedirectURI  string `json:"redirect_uri"`
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		DeviceCode   string `json:"device_code"`
		DeviceID     string `json:"device_id"`
		Platform     string `json:"platform"`
		DeviceName   string `json:"device_name"`
	}
	if !readDesktopAuth(w, r, &request) {
		return
	}
	client := auth.SessionClient{ID: request.DeviceID, Platform: request.Platform, DeviceName: request.DeviceName}
	var token string
	var err error
	if request.DeviceCode != "" {
		token, err = s.Auth.ExchangeDeviceGrant(r.Context(), request.DeviceCode, client)
	} else {
		token, err = s.Auth.ExchangeDesktopCode(r.Context(), request.RedirectURI, request.Code, request.CodeVerifier, client)
	}
	if err != nil {
		s.writeDesktopAuth(w, r, nil, err)
		return
	}
	login, err := s.Auth.DesktopSession(r.Context(), "Bearer "+token)
	if err != nil {
		s.writeDesktopAuth(w, r, nil, err)
		return
	}
	s.Devices.CheckDesktops(r.Context(), login.AccountID)
	s.writeDesktopAuth(w, r, map[string]string{"token": token, "account_id": login.AccountID}, nil)
}

func (s DevicesAPI) DesktopLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	account, err := s.Auth.RevokeDesktop(r.Context(), r.Header.Get("Authorization"))
	if err == nil && account != "" {
		s.Devices.CheckDesktops(r.Context(), account)
	}
	s.writeDesktopAuth(w, r, nil, err)
}

func readDesktopAuth(w http.ResponseWriter, r *http.Request, dst any) bool {
	w.Header().Set("Cache-Control", "no-store")
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		apperror.WriteHTTP(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Expected an application/json request")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(body, dst) != nil {
		apperror.WriteHTTP(w, http.StatusBadRequest, "invalid_request", "Invalid desktop sign-in request")
		return false
	}
	return true
}

func (s DevicesAPI) writeDesktopAuth(w http.ResponseWriter, r *http.Request, result map[string]string, err error) {
	if accountapi.WriteNostrAdmissionError(w, err) {
		return
	}
	switch {
	case err == nil && result == nil:
		w.WriteHeader(http.StatusNoContent)
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	case errors.Is(err, auth.ErrDevicePending), errors.Is(err, auth.ErrDeviceExpired), errors.Is(err, auth.ErrDeviceDenied):
		detail, _ := apperror.Details(err)
		w.Header().Set(apperror.HTTPCodeHeader, detail.Reason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": detail.Reason})
	case errors.Is(err, auth.ErrCredentials):
		apperror.WriteHTTP(w, http.StatusUnauthorized, "credentials_invalid", "The authorization or login session is invalid")
	case errors.Is(err, auth.ErrDesktopLoginRequest):
		apperror.WriteHTTP(w, http.StatusBadRequest, "invalid_request", apperror.PublicMessage(err))
	case errors.Is(err, auth.ErrMFAReauthRequired):
		apperror.WriteHTTP(w, http.StatusForbidden, "mfa_reauth_required", apperror.PublicMessage(err))
	default:
		if s.Log != nil {
			s.Log.ErrorContext(r.Context(), "desktop sign-in failed", "error_type", endpoint.ErrorType(err))
		}
		apperror.WriteHTTP(w, http.StatusInternalServerError, "internal", "Could not complete desktop sign-in")
	}
}
