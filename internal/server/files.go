package server

import (
	"context"

	v1 "clara-cloud/internal/rpc/clara/v1"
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
