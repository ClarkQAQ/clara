package storageapi

import (
	"context"
	"encoding/base64"
	"io/fs"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

func (s StorageAPI) MakeDirectory(ctx context.Context, req *connect.Request[v1.MakeDirectoryRequest]) (*connect.Response[v1.MakeDirectoryResponse], error) {
	return endpoint.AccountAction[v1.MakeDirectoryResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.Mkdir(ctx, accountID, req.Msg.Path, 0755, false)
	})
}

func (s StorageAPI) MoveFile(ctx context.Context, req *connect.Request[v1.MoveFileRequest]) (*connect.Response[v1.MoveFileResponse], error) {
	return endpoint.AccountAction[v1.MoveFileResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.Rename(ctx, accountID, req.Msg.From, req.Msg.To)
	})
}

func (s StorageAPI) CopyFile(ctx context.Context, req *connect.Request[v1.CopyFileRequest]) (*connect.Response[v1.CopyFileResponse], error) {
	return endpoint.AccountAction[v1.CopyFileResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.Copy(ctx, accountID, req.Msg.From, req.Msg.To)
	})
}

func (s StorageAPI) DeleteFile(ctx context.Context, req *connect.Request[v1.DeleteFileRequest]) (*connect.Response[v1.DeleteFileResponse], error) {
	return endpoint.AccountAction[v1.DeleteFileResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.Remove(ctx, accountID, req.Msg.Path, req.Msg.Recursive)
	})
}

func (s StorageAPI) DeleteFiles(ctx context.Context, req *connect.Request[v1.DeleteFilesRequest]) (*connect.Response[v1.DeleteFilesResponse], error) {
	return endpoint.AccountAction[v1.DeleteFilesResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		files := make([]blob.DeleteFileTarget, 0, len(req.Msg.Files))
		for _, file := range req.Msg.Files {
			files = append(files, blob.DeleteFileTarget{
				ID: file.GetId(), Path: file.GetPath(), Recursive: file.GetRecursive(), ConversationFile: file.GetConversationFile(),
			})
		}
		return s.Blobs.DeleteFiles(ctx, accountID, files)
	})
}

func (s StorageAPI) ListConversationFiles(ctx context.Context, req *connect.Request[v1.ListConversationFilesRequest]) (*connect.Response[v1.ListConversationFilesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if len(req.Msg.PageToken) > 128 {
		return nil, s.RPCError(ctx, fs.ErrInvalid)
	}
	cursor, err := base64.RawURLEncoding.DecodeString(req.Msg.PageToken)
	if err != nil {
		return nil, s.RPCError(ctx, fs.ErrInvalid)
	}
	files, next, err := s.Blobs.ListConversationFiles(ctx, account.ID, req.Msg.Term, string(cursor), 50)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListConversationFilesResponse{NextPageToken: base64.RawURLEncoding.EncodeToString([]byte(next))}
	for _, file := range files {
		msg.Files = append(msg.Files, &v1.ConversationFile{
			Id: file.ID, Path: file.Path, Name: file.Name, Size: file.Size, CreatedAt: file.Modified.UnixMilli(),
			ConversationId: file.ConversationID, ConversationTitle: file.ConversationTitle, ConversationDeleted: file.ConversationDeleted,
		})
	}
	return connect.NewResponse(msg), nil
}

func (s StorageAPI) ListTrash(ctx context.Context, req *connect.Request[v1.ListTrashRequest]) (*connect.Response[v1.ListTrashResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if len(req.Msg.PageToken) > 128 {
		return nil, s.RPCError(ctx, fs.ErrInvalid)
	}
	cursor, err := base64.RawURLEncoding.DecodeString(req.Msg.PageToken)
	if err != nil {
		return nil, s.RPCError(ctx, fs.ErrInvalid)
	}
	const pageSize = 50
	items, err := s.Blobs.SearchTrash(ctx, account.ID, req.Msg.Query, string(cursor), pageSize+1)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListTrashResponse{RetentionMillis: s.Blobs.TrashRetention().Milliseconds()}
	if len(items) > pageSize {
		items = items[:pageSize]
		msg.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(items[pageSize-1].Cursor()))
	}
	for _, item := range items {
		msg.Items = append(msg.Items, &v1.TrashItem{
			Id: item.ID, Path: item.Path, Directory: item.Directory, Size: item.Size,
			DeletedAt: item.DeletedAt.UnixMilli(), ExpiresAt: item.ExpiresAt.UnixMilli(),
			LibraryKind: item.LibraryKind(),
		})
	}
	return connect.NewResponse(msg), nil
}

func (s StorageAPI) RestoreTrash(ctx context.Context, req *connect.Request[v1.RestoreTrashRequest]) (*connect.Response[v1.RestoreTrashResponse], error) {
	return endpoint.AccountAction[v1.RestoreTrashResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.RestoreTrash(ctx, accountID, req.Msg.Id)
	})
}

func (s StorageAPI) PurgeTrash(ctx context.Context, req *connect.Request[v1.PurgeTrashRequest]) (*connect.Response[v1.PurgeTrashResponse], error) {
	return endpoint.AccountAction[v1.PurgeTrashResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.PurgeTrash(ctx, accountID, req.Msg.Id)
	})
}

func (s StorageAPI) ClearTrash(ctx context.Context, req *connect.Request[v1.ClearTrashRequest]) (*connect.Response[v1.ClearTrashResponse], error) {
	return endpoint.AccountAction[v1.ClearTrashResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Blobs.ClearTrash(ctx, accountID)
	})
}
