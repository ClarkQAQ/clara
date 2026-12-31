package desktopfixture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/apperror"
	"clara/pkg/appwire"
)

// CheckDeviceAuthorization exercises approval, denial and exchange over HTTP.
func CheckDeviceAuthorization(t *testing.T, handler http.Handler, token, account string) {
	t.Helper()
	post := func(path, token, body string, status int, reason string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://cloud.test/api/desktop/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != status || res.Header().Get("Cache-Control") != "no-store" || res.Header().Get(apperror.HTTPCodeHeader) != reason {
			t.Fatalf("%s: status=%d headers=%v", path, res.Code, res.Header())
		}
		if reason != "" && path == "token" {
			var response struct{ Error string }
			if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || response.Error != reason {
				t.Fatalf("expected poll error %q, got %q", reason, response.Error)
			}
		}
		return res
	}
	for _, approve := range []bool{false, true} {
		r := post("device/code", "", "", 200, "")
		var a appwire.DeviceAuthorization
		if err := json.Unmarshal(r.Body.Bytes(), &a); err != nil || a.DeviceCode == "" || a.UserCode == "" ||
			a.VerificationURI != "https://cloud.test/desktop/authorize?device=1" || a.VerificationURIComplete != a.VerificationURI+"&user_code="+a.UserCode ||
			a.ExpiresIn <= 0 || a.Interval <= 0 {
			t.Fatalf("invalid device grant: %v", err)
		}
		body := `{"device_id":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","device_code":"` + a.DeviceCode + `"}`
		post("token", "", body, 400, "authorization_pending")
		decision, _ := json.Marshal(map[string]any{"user_code": a.UserCode, "approve": approve})
		post("device/authorize", "", string(decision), 401, "credentials_invalid")
		post("device/authorize", token, string(decision), 204, "")
		post("device/authorize", token, string(decision), 400, "expired_token")
		if !approve {
			post("token", "", body, 400, "access_denied")
			continue
		}
		r = post("token", "", body, 200, "")
		var login map[string]string
		if err := json.Unmarshal(r.Body.Bytes(), &login); err != nil || login["account_id"] != account || login["token"] == "" {
			t.Fatalf("invalid login: %v", err)
		}
		post("token", "", body, 400, "expired_token")
		post("logout", login["token"], "", 204, "")
	}
}
