package accountapi

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"clara/internal/apperror"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/authzen"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/pkg/util/weborigin"
	"github.com/labstack/echo/v5"
	"google.golang.org/protobuf/encoding/protojson"
)

var errNostrRequest = apperror.New("nostr_request_invalid", "Invalid Nostr request body")

func (s AccountAPI) AccountRoutes(api *echo.Group, appendTrailingSlash echo.HandlerFunc) {
	nostr := api.Group("/nostr")
	nostr.POST("/login", echo.WrapHandler(http.HandlerFunc(s.NostrLogin)))
	nostr.POST("/link/begin", echo.WrapHandler(s.BeginNostrAction(auth.NostrLink)))
	nostr.POST("/link", echo.WrapHandler(s.FinishNostrAction(auth.NostrLink)))
	nostr.POST("/reauth/begin", echo.WrapHandler(s.BeginNostrAction(auth.NostrReauth)))
	nostr.POST("/reauth", echo.WrapHandler(s.FinishNostrAction(auth.NostrReauth)))
	nostr.POST("/unlink", echo.WrapHandler(http.HandlerFunc(s.UnlinkNostr)))
	if s.OIDC != nil {
		api.Any("/oidc/*", echo.WrapHandler(s.OIDC))
		api.Any("/oidc", appendTrailingSlash)
	}
}

func (s AccountAPI) NostrLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Timezone  string `json:"timezone"`
		BrowserID string `json:"browser_id"`
	}
	proof, err := s.readNostrProof(w, r, &input, true)
	if err != nil {
		s.nostrError(w, r, err)
		return
	}
	client := auth.BrowserSessionClient(input.BrowserID, r.UserAgent())
	account, result, err := s.Auth.LoginNostr(r.Context(), proof.Pubkey, proof.EventID, proof.ExpiresAt, input.Timezone, client)
	if err != nil {
		s.nostrError(w, r, err)
		return
	}
	data, err := protojson.Marshal(loginResponse(account, result))
	if err != nil {
		s.nostrError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s AccountAPI) BeginNostrAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		challenge, err := s.Auth.BeginNostrAction(r.Context(), r.Header.Get("Authorization"), weborigin.FromRequest(r), action)
		if err != nil {
			s.nostrError(w, r, err)
			return
		}
		endpoint.WriteJSON(w, http.StatusOK, map[string]string{"challenge": challenge})
	}
}

func (s AccountAPI) FinishNostrAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var input struct {
			Challenge string `json:"challenge"`
		}
		proof, err := s.readNostrProof(w, r, &input, false)
		if err == nil {
			err = s.Auth.FinishNostrAction(r.Context(), input.Challenge, weborigin.FromRequest(r), action, proof.Pubkey, proof.EventID, proof.ExpiresAt)
		}
		if err != nil {
			s.nostrError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s AccountAPI) UnlinkNostr(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rp := s.Passkeys.ForOrigin(weborigin.FromRequest(r))
	if err := s.Auth.RemoveNostr(r.Context(), r.Header.Get("Authorization"), rp.RPID(), s.OIDC.Issuers()); err != nil {
		s.nostrError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s AccountAPI) readNostrProof(w http.ResponseWriter, r *http.Request, dst any, optionalBody bool) (auth.NostrProof, error) {
	if !s.Auth.NostrEnabled() {
		return auth.NostrProof{}, auth.ErrNostrDisabled
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || (len(body) == 0 && !optionalBody) {
		return auth.NostrProof{}, errNostrRequest
	}
	origin := weborigin.FromRequest(r)
	var target string
	if origin != "" {
		target = origin + r.URL.RequestURI()
	}
	authorization := r.Header.Values("Authorization")
	if len(authorization) != 1 {
		return auth.NostrProof{}, auth.ErrNostrProof
	}
	proof, err := auth.VerifyNIP98(authorization[0], target, r.Method, body, time.Now())
	if err != nil {
		return auth.NostrProof{}, err
	}
	if len(body) > 0 {
		kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || kind != "application/json" || json.Unmarshal(body, dst) != nil {
			return auth.NostrProof{}, errNostrRequest
		}
	}
	return proof, nil
}

func (s AccountAPI) nostrError(w http.ResponseWriter, r *http.Request, err error) {
	if WriteNostrAdmissionError(w, err) {
		return
	}
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, auth.ErrNostrProof), errors.Is(err, auth.ErrNostrReplay), errors.Is(err, auth.ErrCredentials):
		status = http.StatusUnauthorized
	case errors.Is(err, errNostrRequest), errors.Is(err, auth.ErrNostrChallenge):
		status = http.StatusBadRequest
	case errors.Is(err, auth.ErrRegistration), errors.Is(err, auth.ErrDelegatedSession), errors.Is(err, auth.ErrSecurityVerification), errors.Is(err, auth.ErrLastLoginMethod):
		status = http.StatusForbidden
	case errors.Is(err, auth.ErrNostrInUse), errors.Is(err, auth.ErrNostrAlreadyLinked):
		status = http.StatusConflict
	}
	if status == http.StatusInternalServerError {
		if s.Log != nil {
			s.Log.ErrorContext(r.Context(), "Nostr authentication failed", "error_type", endpoint.ErrorType(err))
		}
		apperror.WriteHTTP(w, status, "internal", "Nostr authentication could not be completed")
		return
	}
	detail, _ := apperror.Details(err)
	apperror.WriteHTTP(w, status, detail.Reason, apperror.PublicMessage(err))
}

func WriteNostrAdmissionError(w http.ResponseWriter, err error) bool {
	status := http.StatusForbidden
	switch {
	case errors.Is(err, auth.ErrNostrDisabled), errors.Is(err, authzen.ErrDenied):
	case errors.Is(err, authzen.ErrUnavailable):
		status = http.StatusServiceUnavailable
	default:
		return false
	}
	detail, _ := apperror.Details(err)
	apperror.WriteHTTP(w, status, detail.Reason, apperror.PublicMessage(err))
	return true
}
