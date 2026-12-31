package containersapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	audit "clara/internal/selected/audit/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/observability/cloud/api"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/internal/selected/storage/cloud/api"
	"clara/internal/transport"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
	"connectrpc.com/connect"
)

type ContainersAPI struct{ *endpoint.Context }

func (s ContainersAPI) containerAdmin(ctx context.Context, header http.Header, op, id string) error {
	actor, err := s.AdminActor(ctx, header)
	if err != nil {
		return err
	}
	if op == "list" || op == "terminal.read" || op == "terminal.resize" {
		return nil
	}
	return s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		return audit.Record(ctx, tx, actor, "container."+op, id, nil, nil, nil)
	})
}
func (s ContainersAPI) ContainerAction(ctx context.Context, req *connect.Request[v1.ContainerActionRequest]) (*connect.Response[v1.ContainerActionResponse], error) {
	actor, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Containers == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("container service unavailable"))
	}
	input := req.Msg
	if input.Admin {
		op := input.Action
		if op == "terminal" {
			var t struct{ Op string }
			if json.Unmarshal([]byte(input.BodyJson), &t) != nil {
				return nil, s.RPCError(ctx, fs.ErrInvalid)
			}
			op += "." + t.Op
		}
		if err = s.containerAdmin(ctx, req.Header(), op, input.Id); err != nil {
			return nil, err
		}
	}
	var result any
	if input.Action == "copy" || input.Action == "move" {
		err = s.transferContainerPath(ctx, actor.ID, input)
	} else {
		result, err = s.Containers.Action(ctx, actor.ID, input.Admin, input.Action, input.Id, input.BodyJson)
	}
	if err != nil {
		switch {
		case errs.IsCode(err, errs.CodeConflict):
			return nil, endpoint.ConnectError(connect.CodeAlreadyExists, err)
		case errs.IsCode(err, errs.CodeForbidden):
			return nil, endpoint.ConnectError(connect.CodePermissionDenied, err)
		case errs.IsCode(err, errs.CodeInvalidArgument):
			return nil, endpoint.ConnectError(connect.CodeInvalidArgument, err)
		case errs.IsCode(err, errs.CodeNotFound):
			return nil, endpoint.ConnectError(connect.CodeNotFound, err)
		case errs.IsCode(err, errs.CodeUnsupported):
			return nil, endpoint.ConnectError(connect.CodeFailedPrecondition, err)
		}
		if _, ok := apperror.Details(err); ok {
			return nil, endpoint.ConnectError(connect.CodeFailedPrecondition, err)
		}
		return nil, s.RPCError(ctx, err)
	}
	out := &v1.ContainerActionResponse{}
	if state, ok := result.(spec.State); ok && input.Admin && input.Action == "list" {
		out.Accounts, err = s.ContainerAccounts(ctx, state)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
	}
	b, err := json.Marshal(result)
	out.ResultJson = string(b)
	return endpoint.Response(out, s.RPCError(ctx, err))
}

func (s ContainersAPI) ContainerAccounts(ctx context.Context, state spec.State) (map[string]*v1.AccountReference, error) {
	accounts := make(map[string]*v1.AccountReference)
	for _, item := range state.Containers {
		if item.AccountID != "" {
			accounts[item.AccountID] = nil
		}
	}
	// Keep each IN clause within SQLite's parameter budget even for large inventories.
	for batch := range slices.Chunk(slices.Collect(maps.Keys(accounts)), 500) {
		labels, err := observabilityapi.ObservabilityAPI{Context: s.Context}.AccountLabels(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, id := range batch {
			accounts[id] = observabilityapi.AccountReference(labels, id, "")
		}
	}
	return accounts, nil
}

func (s ContainersAPI) ContainerTransfer(w http.ResponseWriter, r *http.Request, actor string) {
	ctx := r.Context()
	query := r.URL.Query()
	id, op := query.Get("id"), query.Get("action")
	admin := query.Get("admin") == "true"
	if admin {
		if err := s.containerAdmin(ctx, r.Header, op, id); err != nil {
			storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, fs.ErrPermission)
			return
		}
	}
	if r.Method == http.MethodPost && (op == "loadImage" || op == "loadArtifact" || op == "upload") {
		r = s.UploadRequest(w, r)
		ctx = r.Context()
	}
	var body io.ReadCloser
	var err error
	var size int64
	var out any
	switch {
	case admin && r.Method == "POST" && (op == "loadArtifact" || op == "loadImage"):
		out, err = s.Containers.Load(ctx, op, query.Get("name"), query.Get("platform"), r.Body)
	case admin && r.Method == "GET" && (op == "artifact" || op == "image"):
		var offset int64
		value := r.Header.Get("Range")
		if value != "" {
			offset, err = strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(value, "bytes="), "-"), 10, 64)
			if err != nil || offset < 0 || value != fmt.Sprintf("bytes=%d-", offset) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
		}
		body, size, err = s.Containers.Object(ctx, id, op == "image", offset)
		if err == nil {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.FormatInt(size-offset, 10))
			if value != "" {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size))
				w.WriteHeader(http.StatusPartialContent)
			}
		}
	case r.Method == "GET" && op == "download" || r.Method == "POST" && op == "upload":
		owner, e := s.Containers.Owner(ctx, actor, admin, id)
		if e != nil {
			storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, e)
			return
		}
		f, close, e := s.Containers.Files(ctx, owner, id)
		if e != nil {
			storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, e)
			return
		}
		defer close()
		p, e := corefs.Clean(query.Get("path"))
		if e != nil {
			storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, fs.ErrInvalid)
			return
		}
		if op == "upload" {
			out, err = corefs.WriteStream(ctx, f, p, r.Body, corefs.WriteOptions{Mode: 0644, Overwrite: query.Get("overwrite") == "true" || query.Get("overwrite") == "1"})
		} else {
			body, err = f.Open(ctx, p)
		}
	default:
		err = fs.ErrPermission
	}
	if err != nil {
		if transport.WriteUploadError(w, r) {
			return
		}
		if d, ok := apperror.Details(err); ok {
			apperror.WriteHTTP(w, http.StatusConflict, d.Reason, apperror.PublicMessage(err))
			return
		}
		storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, err)
		return
	}
	if body != nil {
		defer body.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		if _, err := io.Copy(storageapi.StorageAPI{Context: s.Context}.TransferWriter(w, r), body); err != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s ContainersAPI) transferContainerPath(ctx context.Context, actor string, q *v1.ContainerActionRequest) error {
	var input struct {
		From, To  string
		Overwrite bool
	}
	if json.Unmarshal([]byte(q.BodyJson), &input) != nil || !strings.Contains(input.From, "://") || !strings.Contains(input.To, "://") {
		return fs.ErrInvalid
	}
	a, err := agentfs.Resolve(input.From, "")
	if err != nil {
		return fs.ErrInvalid
	}
	b, err := agentfs.Resolve(input.To, "")
	if err != nil {
		return fs.ErrInvalid
	}
	matches := func(t agentfs.Target) bool { return t.Scheme == "container" && t.Alias == q.Id }
	if !matches(a) && !matches(b) {
		return fs.ErrInvalid
	}
	owner, err := s.Containers.Owner(ctx, actor, q.Admin, q.Id)
	if err != nil {
		return err
	}
	files := agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: owner, RemoteAllowed: true, Cwd: agentfs.DefaultCwd}
	return corefs.New(files).Transfer(ctx, corefs.Path(input.From), corefs.Path(input.To), corefs.TransferOptions{Move: q.Action == "move", Overwrite: input.Overwrite})
}
