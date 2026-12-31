package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"clara/internal/selected/settings/cloud"
)

var (
	errCodexPending  = errors.New("device authorization pending")
	errCodexSlowDown = errors.New("device authorization slow down")
)

func (s *Service) codexDeviceRequest(ctx context.Context, limits runtimesettings.ChannelLimits, action string, input map[string]string, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return s.codexPost(ctx, limits, "/api/accounts/deviceauth/"+action, "application/json", bytes.NewReader(body), output)
}

func (s *Service) codexPost(ctx context.Context, _ runtimesettings.ChannelLimits, path, mime string, body io.Reader, output any) error {
	ctx, cancel := context.WithTimeout(ctx, s.Auth.Settings.Limits().HTTPTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.codexIssuer()+path, body)
	if err != nil {
		return ErrCodexLoginFailed
	}
	request.Header.Set("Content-Type", mime)
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", "Bun/"+codexBunVersion)
	response, err := modelClient().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrCodexLoginFailed
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		if json.NewDecoder(response.Body).Decode(output) != nil {
			return ErrCodexLoginFailed
		}
		return nil
	}
	if response.StatusCode >= 500 {
		return ErrCodexLoginFailed
	}
	var result struct {
		Error json.RawMessage `json:"error"`
		Code  string          `json:"code"`
	}
	_ = json.NewDecoder(response.Body).Decode(&result)
	var code string
	if json.Unmarshal(result.Error, &code) != nil {
		var nested struct{ Code string }
		_ = json.Unmarshal(result.Error, &nested)
		code = nested.Code
	}
	switch cmp.Or(code, result.Code) {
	case "deviceauth_authorization_pending", "authorization_pending":
		return errCodexPending
	case "slow_down":
		return errCodexSlowDown
	case "access_denied", "authorization_declined":
		return ErrCodexLoginDenied
	case "expired_token", "device_code_expired":
		return ErrCodexLoginExpired
	case "invalid_grant", "invalid_refresh_token", "refresh_token_expired", "refresh_token_reused", "refresh_token_invalidated", "refresh_token_revoked":
		return ErrCodexReauthRequired
	}
	if path == "/api/accounts/deviceauth/token" && (response.StatusCode == 403 || response.StatusCode == 404) {
		return errCodexPending
	}
	return ErrCodexLoginFailed
}

func (s *Service) codexToken(ctx context.Context, limits runtimesettings.ChannelLimits, form url.Values) (CodexAuthorization, error) {
	form.Set("client_id", codexClientID)
	var result struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	if err := s.codexPost(ctx, limits, "/oauth/token", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), &result); err != nil {
		return CodexAuthorization{}, err
	}
	account := codexAccount(result.Access)
	if result.Refresh == "" || result.ExpiresIn <= 0 || account == "" {
		return CodexAuthorization{}, ErrCodexLoginFailed
	}
	return CodexAuthorization{AccountID: account, Access: result.Access, Refresh: result.Refresh,
		ExpiresAt: time.Now().Add(time.Duration(result.ExpiresIn) * time.Second).UnixMilli()}, nil
}

func codexAccount(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			ID string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return claims.Auth.ID
}
