// Package wechat is the WeChat (iLink) channel node. It talks the iLink Bot
// protocol — plain HTTP/JSON over a long poll — through one bot account: a QR
// scan signs it in, getupdates carries what people send, and sendmessage takes
// the answers back. The shared gateway does the routing; this file is the wire.
package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"clara/internal/channel/wire"
	"clara/internal/runtimesettings"
	"clara/pkg/util/httputil"
	"clara/pkg/util/transferidle"
)

// Endpoints of the protocol. A test or a private deployment may point the base
// and the CDN somewhere else.
const (
	defaultBaseURL = "https://ilinkai.weixin.qq.com"
	defaultCDNURL  = "https://novac2c.cdn.weixin.qq.com/c2c"

	pathQRCode       = "/ilink/bot/get_bot_qrcode"
	pathQRStatus     = "/ilink/bot/get_qrcode_status"
	pathGetUpdates   = "/ilink/bot/getupdates"
	pathSendMessage  = "/ilink/bot/sendmessage"
	pathGetConfig    = "/ilink/bot/getconfig"
	pathSendTyping   = "/ilink/bot/sendtyping"
	pathGetUploadURL = "/ilink/bot/getuploadurl"
	pathNotifyStart  = "/ilink/bot/msg/notifystart"
	pathNotifyStop   = "/ilink/bot/msg/notifystop"
	channelVersion   = "0.1.0"
)

// Message types and item types of the protocol.
const (
	messageFromUser = 1
	messageFromBot  = 2

	itemText  = 1
	itemImage = 2
	itemVoice = 3
	itemFile  = 4
	itemVideo = 5

	mediaImage = 1
	mediaVideo = 2
	mediaFile  = 3
	mediaVoice = 4

	voiceEncodeSILK = 6
	voiceSampleBits = 16
	voiceSampleRate = 24000

	typingStart = 1
	typingStop  = 2
)

// errSessionExpired is what the API answers when the bot token is no longer
// good and a fresh QR scan is needed.
const errSessionExpired = -14

// Long-lived adapters read the current limits for each request.
type client struct {
	limits  func() runtimesettings.Limits
	baseURL string
	cdnURL  string
	http    *http.Client
}

func newClient(baseURL, cdnURL string, limits func() runtimesettings.Limits) *client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultBaseURL
	}
	if strings.TrimSpace(cdnURL) == "" {
		cdnURL = defaultCDNURL
	}
	return &client{
		baseURL: strings.TrimRight(baseURL, "/"),
		cdnURL:  strings.TrimRight(cdnURL, "/"),
		http:    httputil.Client(0),
		limits:  limits,
	}
}

// apiError is a non-success answer of the iLink API: an HTTP failure or a
// business error code carried in the body.
type apiError struct {
	status  int
	code    int
	message string
}

func (e *apiError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("ilink: %s (http=%d code=%d)", e.message, e.status, e.code)
	}
	return fmt.Sprintf("ilink: http=%d code=%d", e.status, e.code)
}

// expired reports the one error that means the login is gone.
func (e *apiError) expired() bool { return e.code == errSessionExpired }

// baseInfo travels in every request body.
func baseInfo() map[string]string {
	return map[string]string{"channel_version": channelVersion}
}

// authHeaders are what every business call carries: the bearer token and a
// fresh anti-replay nonce.
func authHeaders(token string) http.Header {
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("AuthorizationType", "ilink_bot_token")
	header.Set("Authorization", "Bearer "+token)
	header.Set("X-WECHAT-UIN", randomUIN())
	return header
}

// randomUIN makes the per-request nonce: a random uint32, in decimal, base64
// encoded, which is what the protocol asks for.
func randomUIN() string {
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	value := binary.BigEndian.Uint32(buf[:])
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(value), 10)))
}

// post sends one JSON body and answers the raw successful body, or an apiError.
func (c *client) post(ctx context.Context, path, token string, body any, timeout time.Duration) (json.RawMessage, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	for key, values := range authHeaders(token) {
		request.Header[key] = values
	}
	return c.do(request)
}

// get sends one query and answers the raw successful body.
func (c *client) get(ctx context.Context, path string, query url.Values, timeout time.Duration) (json.RawMessage, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(callCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	// The QR endpoints carry no token; only the common headers.
	request.Header.Set("X-WECHAT-UIN", randomUIN())
	return c.do(request)
}

// do runs one request and folds an HTTP or business failure into an apiError.
func (c *client) do(request *http.Request) (json.RawMessage, error) {
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("ilink: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("ilink: %w", err)
	}
	if response.StatusCode >= 400 {
		return nil, &apiError{status: response.StatusCode, message: strings.TrimSpace(string(raw))}
	}
	var head struct {
		Ret     int    `json:"ret"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	_ = json.Unmarshal(raw, &head)
	if head.Ret != 0 || head.ErrCode != 0 {
		code := head.ErrCode
		if code == 0 {
			code = head.Ret
		}
		return nil, &apiError{status: response.StatusCode, code: code, message: head.ErrMsg}
	}
	return json.RawMessage(raw), nil
}

// qrCode asks for a fresh login QR code. The tokens this deployment already
// holds travel with the request, so the platform can answer that an account is
// already bound instead of handing out a second bot for it.
func (c *client) qrCode(ctx context.Context, tokens []string) (qrCodeResponse, error) {
	if tokens == nil {
		tokens = []string{}
	}
	body := map[string]any{"local_token_list": tokens}
	raw, err := c.post(ctx, pathQRCode+"?bot_type=3", "", body, c.limits().HTTPTimeout)
	if err != nil {
		return qrCodeResponse{}, err
	}
	var answer qrCodeResponse
	if err := json.Unmarshal(raw, &answer); err != nil {
		return qrCodeResponse{}, err
	}
	return answer, nil
}

// qrStatus polls the state of one QR code, submitting a pairing code when the
// server asks for one.
func (c *client) qrStatus(ctx context.Context, code, verifyCode string) (qrStatusResponse, error) {
	query := url.Values{"qrcode": []string{code}}
	if verifyCode != "" {
		query.Set("verify_code", verifyCode)
	}
	raw, err := c.get(ctx, pathQRStatus, query, c.limits().HTTPTimeout)
	if err != nil {
		return qrStatusResponse{}, err
	}
	var answer qrStatusResponse
	if err := json.Unmarshal(raw, &answer); err != nil {
		return qrStatusResponse{}, err
	}
	return answer, nil
}

// getUpdates long polls for messages, handing back the new cursor.
func (c *client) getUpdates(ctx context.Context, token, cursor string) (getUpdatesResponse, error) {
	body := map[string]any{"get_updates_buf": cursor, "base_info": baseInfo()}
	raw, err := c.post(ctx, pathGetUpdates, token, body, c.limits().WeChatPollTimeout)
	if err != nil {
		return getUpdatesResponse{}, err
	}
	var answer getUpdatesResponse
	if err := json.Unmarshal(raw, &answer); err != nil {
		return getUpdatesResponse{}, err
	}
	return answer, nil
}

// sendMessage posts one outgoing message.
func (c *client) sendMessage(ctx context.Context, token string, message outgoingMessage) error {
	body := map[string]any{"msg": message, "base_info": baseInfo()}
	_, err := c.post(ctx, pathSendMessage, token, body, c.limits().HTTPTimeout)
	return err
}

// getConfig reads the typing ticket of one chat.
func (c *client) getConfig(ctx context.Context, token, userID, contextToken string) (string, error) {
	body := map[string]any{
		"ilink_user_id": userID,
		"context_token": contextToken,
		"base_info":     baseInfo(),
	}
	raw, err := c.post(ctx, pathGetConfig, token, body, c.limits().HTTPTimeout)
	if err != nil {
		return "", err
	}
	var answer struct {
		TypingTicket string `json:"typing_ticket"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return "", err
	}
	return answer.TypingTicket, nil
}

// sendTyping shows or clears the typing indicator.
func (c *client) sendTyping(ctx context.Context, token, userID, ticket string, status int) error {
	body := map[string]any{
		"ilink_user_id": userID,
		"typing_ticket": ticket,
		"status":        status,
		"base_info":     baseInfo(),
	}
	_, err := c.post(ctx, pathSendTyping, token, body, c.limits().HTTPTimeout)
	return err
}

// notify tells the server the bot is coming online or going offline.
func (c *client) notify(ctx context.Context, token, path string) error {
	_, err := c.post(ctx, path, token, map[string]any{"base_info": baseInfo()}, c.limits().HTTPTimeout)
	return err
}

// uploadURL asks for the CDN upload parameters of one file.
func (c *client) uploadURL(ctx context.Context, token string, request uploadRequest) (uploadResponse, error) {
	body := map[string]any{
		"filekey":       request.FileKey,
		"media_type":    request.MediaType,
		"to_user_id":    request.ToUserID,
		"rawsize":       request.RawSize,
		"rawfilemd5":    request.RawFileMD5,
		"filesize":      request.FileSize,
		"no_need_thumb": true,
		"aeskey":        request.AESKey,
		"base_info":     baseInfo(),
	}
	raw, err := c.post(ctx, pathGetUploadURL, token, body, c.limits().HTTPTimeout)
	if err != nil {
		return uploadResponse{}, err
	}
	var answer uploadResponse
	if err := json.Unmarshal(raw, &answer); err != nil {
		return uploadResponse{}, err
	}
	return answer, nil
}

// uploadURL adds the upload query parameters a CDN upload needs.
func (c *client) cdnUploadURL(param, fileKey string) string {
	query := url.Values{"encrypted_query_param": []string{param}, "filekey": []string{fileKey}}
	return c.cdnURL + "/upload?" + query.Encode()
}

// downloadURL builds the CDN download address of one encrypted media reference.
func (c *client) downloadURL(param string) string {
	query := url.Values{"encrypted_query_param": []string{param}}
	return c.cdnURL + "/download?" + query.Encode()
}

// uploadCDN puts the encrypted bytes on the CDN and answers the query parameter
// the sent message refers to them by.
func (c *client) uploadCDN(ctx context.Context, address string, ciphertext []byte, fallback string) (string, error) {
	callCtx, idle := transferidle.Start(ctx, transferidle.Timeout(ctx, c.limits().HTTPTimeout))
	defer idle.Stop()
	request, err := http.NewRequestWithContext(callCtx, http.MethodPost, address, idle.Reader(bytes.NewReader(ciphertext)))
	if err != nil {
		return "", err
	}
	request.ContentLength = int64(len(ciphertext))
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := c.http.Do(request)
	if err != nil {
		if cause := context.Cause(callCtx); cause != nil {
			return "", cause
		}
		return "", fmt.Errorf("ilink cdn: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if cause := context.Cause(callCtx); cause != nil {
		return "", cause
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, response.Body)
		return "", fmt.Errorf("ilink cdn: upload failed http=%d %s", response.StatusCode, response.Header.Get("x-error-message"))
	}
	param := response.Header.Get("x-encrypted-param")
	if param == "" {
		param = fallback
	}
	if param == "" {
		return "", fmt.Errorf("ilink cdn: upload response did not include usable encryption parameters")
	}
	return param, nil
}

// downloadCDN fetches the encrypted bytes of one media reference.
func (c *client) downloadCDN(ctx context.Context, address string, limit int64) ([]byte, error) {
	callCtx, idle := transferidle.Start(ctx, transferidle.Timeout(ctx, c.limits().HTTPTimeout))
	defer idle.Stop()
	request, err := http.NewRequestWithContext(callCtx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		if cause := context.Cause(callCtx); cause != nil {
			return nil, cause
		}
		return nil, fmt.Errorf("ilink cdn: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ilink cdn: download failed http=%d", response.StatusCode)
	}
	// PKCS#7 adds a whole block when the plaintext is block-aligned.
	maximum := int64(math.MaxInt64)
	if limit <= math.MaxInt64-aes.BlockSize {
		maximum = limit - limit%aes.BlockSize + aes.BlockSize
	}
	if response.ContentLength > maximum {
		return nil, &wire.FileSizeError{Limit: limit}
	}
	reader := idle.Reader(response.Body)
	if maximum < math.MaxInt64 {
		reader = io.LimitReader(reader, maximum+1)
	}
	body, err := io.ReadAll(reader)
	if int64(len(body)) > maximum {
		return nil, &wire.FileSizeError{Limit: limit}
	}
	if cause := context.Cause(callCtx); cause != nil {
		return nil, cause
	}
	return body, err
}
