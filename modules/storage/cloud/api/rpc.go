package storageapi

import (
	"cmp"
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s StorageAPI) ListFiles(ctx context.Context, req *connect.Request[v1.ListFilesRequest]) (*connect.Response[v1.ListFilesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	path := cmp.Or(req.Msg.Path, "/")
	list, next, err := s.Blobs.SearchFiles(ctx, account.ID, path, req.Msg.Term, req.Msg.Cursor, int(req.Msg.Limit))
	msg := &v1.ListFilesResponse{NextCursor: next}
	for _, value := range list {
		item := &v1.File{Id: value.ID, Path: value.Path, Directory: value.Mode.IsDir(), Size: value.Size, ModifiedAt: value.Modified.UnixMilli()}
		item.EntryId = value.ID
		msg.Files = append(msg.Files, item)
	}
	return endpoint.Response(msg, s.RPCError(ctx, err))
}
