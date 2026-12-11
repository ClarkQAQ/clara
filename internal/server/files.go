package server

import (
	"context"
	"encoding/base64"
	"io/fs"

	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) MakeDirectory(ctx context.Context, req *connect.Request[v1.MakeDirectoryRequest]) (*connect.Response[v1.MakeDirectoryResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.Mkdir(ctx, account.ID, req.Msg.Path, 0755, false)
	return response(&v1.MakeDirectoryResponse{}, s.rpcError(ctx, err))
}

func (s *Server) MoveFile(ctx context.Context, req *connect.Request[v1.MoveFileRequest]) (*connect.Response[v1.MoveFileResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.Rename(ctx, account.ID, req.Msg.From, req.Msg.To)
	return response(&v1.MoveFileResponse{}, s.rpcError(ctx, err))
}

func (s *Server) CopyFile(ctx context.Context, req *connect.Request[v1.CopyFileRequest]) (*connect.Response[v1.CopyFileResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.Copy(ctx, account.ID, req.Msg.From, req.Msg.To)
	return response(&v1.CopyFileResponse{}, s.rpcError(ctx, err))
}

func (s *Server) DeleteFile(ctx context.Context, req *connect.Request[v1.DeleteFileRequest]) (*connect.Response[v1.DeleteFileResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.Remove(ctx, account.ID, req.Msg.Path, req.Msg.Recursive)
	return response(&v1.DeleteFileResponse{}, s.rpcError(ctx, err))
}

func (s *Server) DeleteFiles(ctx context.Context, req *connect.Request[v1.DeleteFilesRequest]) (*connect.Response[v1.DeleteFilesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	files := make([]blob.DeleteFileTarget, 0, len(req.Msg.Files))
	for _, file := range req.Msg.Files {
		files = append(files, blob.DeleteFileTarget{
			ID: file.GetId(), Path: file.GetPath(), Recursive: file.GetRecursive(), ConversationFile: file.GetConversationFile(),
		})
	}
	err = s.Blobs.DeleteFiles(ctx, account.ID, files)
	return response(&v1.DeleteFilesResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ListConversationFiles(ctx context.Context, req *connect.Request[v1.ListConversationFilesRequest]) (*connect.Response[v1.ListConversationFilesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if len(req.Msg.PageToken) > 128 {
		return nil, s.rpcError(ctx, fs.ErrInvalid)
	}
	cursor, err := base64.RawURLEncoding.DecodeString(req.Msg.PageToken)
	if err != nil {
		return nil, s.rpcError(ctx, fs.ErrInvalid)
	}
	files, next, err := s.Blobs.ListConversationFiles(ctx, account.ID, req.Msg.Term, string(cursor), 50)
	if err != nil {
		return nil, s.rpcError(ctx, err)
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

func (s *Server) ListTrash(ctx context.Context, req *connect.Request[v1.ListTrashRequest]) (*connect.Response[v1.ListTrashResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if len(req.Msg.PageToken) > 128 {
		return nil, s.rpcError(ctx, fs.ErrInvalid)
	}
	cursor, err := base64.RawURLEncoding.DecodeString(req.Msg.PageToken)
	if err != nil {
		return nil, s.rpcError(ctx, fs.ErrInvalid)
	}
	const pageSize = 50
	items, err := s.Blobs.SearchTrash(ctx, account.ID, req.Msg.Query, string(cursor), pageSize+1)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListTrashResponse{RetentionMillis: s.Blobs.TrashRetention().Milliseconds()}
	if len(items) > pageSize {
		items = items[:pageSize]
		msg.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(items[pageSize-1].Cursor()))
	}
	for _, item := range items {
		msg.Items = append(msg.Items, &v1.TrashItem{
			Id: item.ID, Path: item.Path, Directory: item.Directory, Size: item.Size,
			DeletedAt: item.DeletedAt.UnixMilli(), ExpiresAt: item.ExpiresAt.UnixMilli(), ConversationFile: item.Scope == blob.ConversationFiles,
			LibraryKind: item.LibraryKind(),
		})
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) RestoreTrash(ctx context.Context, req *connect.Request[v1.RestoreTrashRequest]) (*connect.Response[v1.RestoreTrashResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.RestoreTrashResponse{}, s.rpcError(ctx, s.Blobs.RestoreTrash(ctx, account.ID, req.Msg.Id)))
}

func (s *Server) PurgeTrash(ctx context.Context, req *connect.Request[v1.PurgeTrashRequest]) (*connect.Response[v1.PurgeTrashResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.PurgeTrashResponse{}, s.rpcError(ctx, s.Blobs.PurgeTrash(ctx, account.ID, req.Msg.Id)))
}

func (s *Server) ClearTrash(ctx context.Context, req *connect.Request[v1.ClearTrashRequest]) (*connect.Response[v1.ClearTrashResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.ClearTrashResponse{}, s.rpcError(ctx, s.Blobs.ClearTrash(ctx, account.ID)))
}
