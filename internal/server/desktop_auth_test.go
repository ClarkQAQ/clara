package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/testutil/desktopfixture"
	"connectrpc.com/connect"
)

func TestDesktopBrowserSignInHTTP(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	handler := fixture.app.Handler(fixture.app.Auth.Config)
	const redirect = "http://127.0.0.1:49701/oauth/callback"
	const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	post := func(path, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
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
	const logoutPath = "/api/desktop/logout"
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
		var login struct {
			Token     string `json:"token"`
			AccountID string `json:"account_id"`
		}
		if err := json.Unmarshal(exchanged.Body.Bytes(), &login); err != nil || login.Token == "" || login.AccountID != "one" {
			t.Fatalf("invalid token response: %v", err)
		}
		post(tokenPath, "", string(body), http.StatusUnauthorized)
		return login.Token
	}
	old, current := exchange(), exchange()
	if login, err := fixture.app.Auth.DesktopSession(t.Context(), "Bearer "+current); err != nil || login.AccountID != "one" || login.ClientID != deviceID {
		t.Fatalf("invalid desktop session: %v, %v", login, err)
	}
	if _, err := fixture.app.Auth.DesktopSession(t.Context(), "Bearer "+old); !errors.Is(err, auth.ErrCredentials) {
		t.Fatalf("replaced desktop token authentication: %v", err)
	}
	if _, err := fixture.app.endpoints().GetAccount(t.Context(), preferenceRequest(&v1.GetAccountRequest{}, current)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("device token accepted for account access: %v", err)
	}
	if _, err := fixture.app.endpoints().ListModels(t.Context(), preferenceRequest(&v1.ListModelsRequest{}, current)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("device token accepted for model access: %v", err)
	}
	post(logoutPath, fixture.token["one"], "", http.StatusUnauthorized)
	post(logoutPath, current, "", http.StatusNoContent)
	post(logoutPath, current, "", http.StatusNoContent)
	if _, err := fixture.app.Auth.DesktopSession(t.Context(), "Bearer "+current); !errors.Is(err, auth.ErrCredentials) {
		t.Fatalf("desktop session still valid after logout: %v", err)
	}
	if _, err := fixture.app.Auth.AuthenticateSession(t.Context(), "Bearer "+fixture.token["one"]); err != nil {
		t.Fatalf("browser session invalidated by device logout: %v", err)
	}
}

func TestDesktopDeviceSignInHTTP(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	desktopfixture.CheckDeviceAuthorization(t, fixture.app.Handler(fixture.app.Auth.Config), fixture.token["one"], "one")
}
