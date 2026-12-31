package observabilityapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clara/ent/cloud/account"
	"clara/ent/cloud/session"
	"clara/internal/apipath"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	requestlog "clara/internal/selected/observability/cloud"
	"connectrpc.com/connect"
)

type requestExport struct {
	Session       string
	Filter        requestlog.Filter
	IncludeBodies bool
	Expires       time.Time
}

type ExportTickets struct {
	mu    sync.Mutex
	items map[string]requestExport
}

func (s ObservabilityAPI) CreateRequestLogExport(ctx context.Context, req *connect.Request[v1.CreateRequestLogExportRequest]) (*connect.Response[v1.CreateRequestLogExportResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	filter := RequestFilter(req.Msg.Filter)
	if !ValidRange(filter.From, filter.Until) || filter.Until == 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	sum := sha256.Sum256([]byte(strings.TrimPrefix(req.Header().Get("Authorization"), "Bearer ")))
	ticket := requestExport{Session: hex.EncodeToString(sum[:]), Filter: filter, IncludeBodies: req.Msg.IncludeBodies, Expires: time.Now().Add(time.Minute)}
	tickets := s.State
	tickets.mu.Lock()
	defer tickets.mu.Unlock()
	if tickets.items == nil {
		tickets.items = map[string]requestExport{}
	}
	for key, item := range tickets.items {
		if !item.Expires.After(time.Now()) {
			delete(tickets.items, key)
		}
	}
	if len(tickets.items) >= 128 {
		return nil, endpoint.ConnectError(connect.CodeResourceExhausted, host.ErrBusy)
	}
	tickets.items[token] = ticket
	result := connect.NewResponse(&v1.CreateRequestLogExportResponse{Url: apipath.Prefix + "/admin/request-logs/export/" + token})
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}

func (s ObservabilityAPI) DownloadRequestLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	key := r.PathValue("ticket")
	tickets := s.State
	tickets.mu.Lock()
	ticket, ok := tickets.items[key]
	delete(tickets.items, key)
	tickets.mu.Unlock()
	if !ok || !ticket.Expires.After(time.Now()) {
		http.NotFound(w, r)
		return
	}
	allowed, err := s.Auth.DB.Account.Query().Where(account.Admin(true), account.Disabled(false),
		account.HasSessionsWith(session.IDEQ(ticket.Session))).Exist(r.Context())
	if err != nil || !allowed {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="request-logs.jsonl"`)
	w.Header().Set("Cache-Control", "private, no-store")
	encoder := json.NewEncoder(w)
	err = requestlog.New(s.Auth.DB).Download(r.Context(), ticket.Filter, ticket.IncludeBodies, func(e requestlog.Entry, input, output requestlog.Body) error {
		if !ticket.IncludeBodies {
			return encoder.Encode(e)
		}
		return encoder.Encode(struct {
			requestlog.Entry
			Input  ExportedBody `json:"input_body"`
			Output ExportedBody `json:"output_body"`
		}{e, exportBody(input), exportBody(output)})
	})
	if err != nil && r.Context().Err() == nil {
		s.Log.Warn("request log export failed", "error_type", endpoint.ErrorType(err))
	}
}

type ExportedBody struct {
	State    string  `json:"state"`
	Format   string  `json:"format,omitempty"`
	Encoding string  `json:"encoding,omitempty"`
	Content  *string `json:"content,omitempty"`
}

func exportBody(body requestlog.Body) ExportedBody {
	value := ExportedBody{State: body.State, Format: body.Format}
	if body.State == "saved" {
		content := string(body.Data)
		value.Encoding = "utf-8"
		if !utf8.Valid(body.Data) {
			value.Encoding = "base64"
			content = base64.StdEncoding.EncodeToString(body.Data)
		}
		value.Content = &content
	}
	return value
}
