package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

type downloadTicket struct {
	Account string
	Path    string
	Hash    string
	Expiry  int64
}

func (s *Server) downloadKey() ([]byte, error) {
	key, err := base64.StdEncoding.Strict().DecodeString(s.Auth.Config.WebSessionKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("WEB_SESSION_KEY is not configured")
	}
	return key, nil
}

func signTicket(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("clara-download-v1\x00" + data))
	return mac.Sum(nil)
}

func (s *Server) CreateDownload(ctx context.Context, req *connect.Request[v1.CreateDownloadRequest]) (*connect.Response[v1.CreateDownloadResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	name, err := blob.Clean(req.Msg.Path)
	if err != nil || name == "/" {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	key, err := s.downloadKey()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	body, err := s.Blobs.Read(ctx, account.ID, name)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	sum := sha256.Sum256(body)
	expires := time.Now().Add(10 * time.Minute).Unix()
	raw, err := json.Marshal(downloadTicket{Account: account.ID, Path: name, Hash: hex.EncodeToString(sum[:]), Expiry: expires})
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	signature := base64.RawURLEncoding.EncodeToString(signTicket(key, encoded))
	path := "/library/download/" + url.PathEscape(encoded+"."+signature)
	return connect.NewResponse(&v1.CreateDownloadResponse{Url: path, ExpiresAt: expires * 1000}), nil
}

func (s *Server) ticketDownload(w http.ResponseWriter, r *http.Request) {
	ticket, err := s.verifyTicket(r.PathValue("ticket"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	body, err := s.Blobs.Read(r.Context(), ticket.Account, ticket.Path)
	sum := sha256.Sum256(body)
	if err != nil || hex.EncodeToString(sum[:]) != ticket.Hash {
		http.NotFound(w, r)
		return
	}
	entry, err := s.Blobs.Stat(r.Context(), ticket.Account, ticket.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveDownload(w, r, ticket.Path, entry.Modified, body)
}

func (s *Server) verifyTicket(raw string) (downloadTicket, error) {
	var ticket downloadTicket
	key, err := s.downloadKey()
	if err != nil {
		return ticket, err
	}
	value, signature, ok := strings.Cut(raw, ".")
	if !ok || len(raw) > 8192 {
		return ticket, agent.ErrInvalid
	}
	auth, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(auth, signTicket(key, value)) {
		return ticket, agent.ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return ticket, err
	}
	if err := json.Unmarshal(data, &ticket); err != nil {
		return ticket, err
	}
	if ticket.Expiry <= time.Now().Unix() {
		return ticket, agent.ErrInvalid
	}
	return ticket, nil
}
