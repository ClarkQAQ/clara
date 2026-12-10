package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/authzen"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/weborigin"
	"google.golang.org/protobuf/encoding/protojson"
)

var errNostrRequest = apperror.New("nostr_request_invalid", "Invalid Nostr request body")

func (s *Server) nostrLogin(w http.ResponseWriter, r *http.Request) {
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
	account, token, err := s.Auth.LoginNostr(r.Context(), proof.Pubkey, proof.EventID, proof.ExpiresAt, input.Timezone, client)
	if err != nil {
		s.nostrError(w, r, err)
		return
	}
	data, err := protojson.Marshal(&v1.LoginResponse{Token: token, Account: asAccount(account)})
	if err != nil {
		s.nostrError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s *Server) beginNostrAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		challenge, err := s.Auth.BeginNostrAction(r.Context(), r.Header.Get("Authorization"), weborigin.FromRequest(r), action)
		if err != nil {
			s.nostrError(w, r, err)
			return
		}
		libraryJSON(w, http.StatusOK, map[string]string{"challenge": challenge})
	}
}

func (s *Server) finishNostrAction(action string) http.HandlerFunc {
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

func (s *Server) unlinkNostr(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rp := s.Passkeys.ForOrigin(weborigin.FromRequest(r))
	if err := s.Auth.RemoveNostr(r.Context(), r.Header.Get("Authorization"), rp.RPID(), s.OIDC.Issuers()); err != nil {
		s.nostrError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readNostrProof(w http.ResponseWriter, r *http.Request, dst any, optionalBody bool) (auth.NostrProof, error) {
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

func (s *Server) nostrError(w http.ResponseWriter, r *http.Request, err error) {
	if writeNostrAdmissionError(w, err) {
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
			s.Log.ErrorContext(r.Context(), "Nostr authentication failed", "error_type", errorType(err))
		}
		apperror.WriteHTTP(w, status, "internal", "Nostr authentication could not be completed")
		return
	}
	detail, _ := apperror.Details(err)
	apperror.WriteHTTP(w, status, detail.Reason, apperror.PublicMessage(err))
}

func writeNostrAdmissionError(w http.ResponseWriter, err error) bool {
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
