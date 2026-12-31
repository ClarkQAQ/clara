package storageapi

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"clara/internal/apipath"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

const downloadLifetime = 10 * time.Minute

var errDownloadKey = errors.New("WEB_SESSION_KEY is not configured")

type DownloadTicket struct {
	Account     string
	Path        string `json:",omitempty"`
	Hash        string `json:",omitempty"`
	Expiry      int64
	Target      TransferTarget `json:",omitzero"`
	Selection   string         `json:",omitempty"`
	Purpose     string         `json:",omitempty"`
	ContentType string         `json:",omitempty"`
}

func (s StorageAPI) downloadKey() ([]byte, error) {
	encoded := s.Auth.Config.WebSessionKey
	fallback := encoded == ""
	if fallback {
		encoded = s.Auth.Config.SecretsConfigKey
	}
	key, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errDownloadKey
	}
	if fallback {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte("clara-file-transfer-ticket-key-v1"))
		return mac.Sum(nil), nil
	}
	return key, nil
}

func signTicket(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("clara-download-v1\x00" + data))
	return mac.Sum(nil)
}

func (s StorageAPI) CreateDownload(ctx context.Context, req *connect.Request[v1.CreateDownloadRequest]) (*connect.Response[v1.CreateDownloadResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	name, err := blob.Clean(req.Msg.Path)
	if err != nil || name == "/" {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	result, err := s.issueTransferDownload(ctx, account.ID, TransferTarget{Kind: "file", Path: name}, "download")
	if errors.Is(err, errDownloadKey) {
		return nil, endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return connect.NewResponse(&v1.CreateDownloadResponse{Url: result.URL, ExpiresAt: result.ExpiresAt}), nil
}

func (s StorageAPI) SignDownloadTicket(ticket DownloadTicket) (string, error) {
	key, err := s.downloadKey()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(ticket)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	signature := base64.RawURLEncoding.EncodeToString(signTicket(key, encoded))
	token := encoded + "." + signature
	if len(token) > maxDownloadTicket {
		return "", fs.ErrInvalid
	}
	return apipath.Prefix + "/library/download/" + token, nil
}

func (s StorageAPI) TicketDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ticket, err := s.verifyTicket(r.PathValue("ticket"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ticket.Target.Kind == "" {
		ticket.Target = TransferTarget{Kind: "file", Path: ticket.Path}
	}
	ticket.Purpose = cmp.Or(ticket.Purpose, "download")
	s.serveDownloadTicket(w, r, ticket)
}

const maxDownloadTicket = 8192

func (s StorageAPI) verifyTicket(raw string) (DownloadTicket, error) {
	var ticket DownloadTicket
	key, err := s.downloadKey()
	if err != nil {
		return ticket, err
	}
	value, signature, ok := strings.Cut(raw, ".")
	if !ok || len(raw) > maxDownloadTicket {
		return ticket, host.ErrInvalid
	}
	auth, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(auth, signTicket(key, value)) {
		return ticket, host.ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return ticket, err
	}
	if err := json.Unmarshal(data, &ticket); err != nil {
		return ticket, err
	}
	if ticket.Expiry <= time.Now().Unix() {
		return ticket, host.ErrInvalid
	}
	return ticket, nil
}
