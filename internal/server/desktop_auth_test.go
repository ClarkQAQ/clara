package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/apperror"
	"clara/internal/auth"
)

func TestDesktopBrowserSignInHTTP(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	handler := fixture.app.Handler(fixture.app.Auth.Config)
	const redirect = "http://127.0.0.1:49701/oauth/callback"
	const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	post := func(path, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(t.Context())
		request.Header.Set("Content-Type", "application/json")
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != status || recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status = %d, cache = %q, body = %q", path, recorder.Code, recorder.Header().Get("Cache-Control"), recorder.Body.String())
		}
		return recorder
	}
	const authorizePath = "/api/desktop/authorize"
	const tokenPath = "/api/desktop/token"
	authorizeBody := `{"redirect_uri":"` + redirect + `","code_challenge":"` + challenge + `"}`
	denied := post(authorizePath, "", authorizeBody, http.StatusUnauthorized)
	if denied.Header().Get(apperror.HTTPCodeHeader) != "credentials_invalid" {
		t.Fatalf("missing credentials error code: %v", denied.Header())
	}
	post(authorizePath, fixture.token["one"], authorizeBody+`{}`, http.StatusBadRequest)
	const deviceID = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	exchange := func() string {
		t.Helper()
		authorized := post(authorizePath, fixture.token["one"], authorizeBody, http.StatusOK)
		var grant struct{ Code string }
		if err := json.Unmarshal(authorized.Body.Bytes(), &grant); err != nil || grant.Code == "" {
			t.Fatalf("invalid authorization response: %v", err)
		}
		body, err := json.Marshal(map[string]string{
			"redirect_uri": redirect, "code": grant.Code, "code_verifier": verifier,
			"device_id": deviceID, "platform": "darwin", "device_name": "Laptop",
		})
		if err != nil {
			t.Fatal(err)
		}
		exchanged := post(tokenPath, "", string(body), http.StatusOK)
		var login struct{ Token string }
		if err := json.Unmarshal(exchanged.Body.Bytes(), &login); err != nil || login.Token == "" {
			t.Fatalf("invalid token response: %v", err)
		}
		post(tokenPath, "", string(body), http.StatusUnauthorized)
		return "Bearer " + login.Token
	}
	old, current := exchange(), exchange()
	if account, err := fixture.app.Auth.AuthenticateDesktop(t.Context(), current); err != nil || account.ID != "one" {
		t.Fatalf("invalid desktop session: %v, %v", account, err)
	}
	if _, err := fixture.app.Auth.AuthenticateDesktop(t.Context(), old); !errors.Is(err, auth.ErrCredentials) {
		t.Fatalf("replaced desktop token authentication: %v", err)
	}
}
