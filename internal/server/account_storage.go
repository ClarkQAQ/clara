package server

import (
	"context"
	"errors"
	"net/http"
	"path"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
)

var _ clarav1connect.AccountStorageServiceHandler = (*Server)(nil)

func storageCall[Req, Res any](s *Server, ctx context.Context, req *connect.Request[Req], run func(string, *Req) (*Res, error)) (*connect.Response[Res], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := run(account.ID, req.Msg)
	return response(value, s.storageRPCError(ctx, err))
}

func storageMember(value blob.ShareGrant) *v1.StorageMember {
	return &v1.StorageMember{
		AccountId: value.AccountID, Name: value.DisplayName, Email: value.Email,
		Role: value.Role, Invited: value.Role != "owner" && value.JoinedAt == 0,
	}
}

func storageShare(value blob.ShareEntry) *v1.StorageShare {
	kind := "file"
	switch {
	case value.Scope == blob.Skills:
		kind = "skill"
	case value.Scope == blob.Knowledge:
		kind = "space"
	case value.Directory:
		kind = "folder"
	}
	return &v1.StorageShare{
		EntryId: value.ID, Name: value.Name, OwnerName: value.OwnerName, Role: value.Role,
		Directory: value.Directory, Kind: kind, SkillVersion: value.Version,
		SkillEnabled: value.EnabledVersion != "", SkillUpdateAvailable: value.EnabledVersion != "" && value.Version != value.EnabledVersion,
	}
}

func (s *Server) ListStorageMembers(ctx context.Context, req *connect.Request[v1.StorageEntryKey]) (*connect.Response[v1.ListStorageMembersResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	members, err := s.Blobs.ListMembers(ctx, account.ID, req.Msg.EntryId)
	if err != nil {
		return nil, s.storageRPCError(ctx, err)
	}
	result := &v1.ListStorageMembersResponse{Members: []*v1.StorageMember{{
		AccountId: account.ID, Name: account.DisplayName, Email: account.Email, Role: "owner",
	}}}
	for _, member := range members {
		result.Members = append(result.Members, storageMember(member))
	}
	return connect.NewResponse(result), nil
}

func (s *Server) InviteStorageMember(ctx context.Context, req *connect.Request[v1.InviteStorageMemberRequest]) (*connect.Response[v1.StorageMember], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.InviteStorageMemberRequest) (*v1.StorageMember, error) {
		member, err := s.Blobs.InviteMember(ctx, actor, msg.EntryId, msg.Email, msg.Role)
		return storageMember(member), err
	})
}

func (s *Server) UpdateStorageMember(ctx context.Context, req *connect.Request[v1.UpdateStorageMemberRequest]) (*connect.Response[v1.StorageMember], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.UpdateStorageMemberRequest) (*v1.StorageMember, error) {
		member, err := s.Blobs.UpdateMember(ctx, actor, msg.EntryId, msg.AccountId, msg.Role)
		return storageMember(member), err
	})
}

func (s *Server) RemoveStorageMember(ctx context.Context, req *connect.Request[v1.StorageMemberKey]) (*connect.Response[v1.StorageEmpty], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.StorageMemberKey) (*v1.StorageEmpty, error) {
		return &v1.StorageEmpty{}, s.Blobs.RemoveMember(ctx, actor, msg.EntryId, msg.AccountId)
	})
}

func (s *Server) ListStorageInvitations(ctx context.Context, req *connect.Request[v1.StorageEmpty]) (*connect.Response[v1.ListStorageInvitationsResponse], error) {
	return storageCall(s, ctx, req, func(actor string, _ *v1.StorageEmpty) (*v1.ListStorageInvitationsResponse, error) {
		items, err := s.Blobs.ListInvitations(ctx, actor)
		result := &v1.ListStorageInvitationsResponse{}
		for _, item := range items {
			entry := storageShare(item.Entry)
			entry.Role = item.Grant.Role
			result.Invitations = append(result.Invitations, entry)
		}
		return result, err
	})
}

func (s *Server) RespondToStorageInvite(ctx context.Context, req *connect.Request[v1.RespondToStorageInviteRequest]) (*connect.Response[v1.StorageEmpty], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.RespondToStorageInviteRequest) (*v1.StorageEmpty, error) {
		return &v1.StorageEmpty{}, s.Blobs.RespondToInvite(ctx, actor, msg.EntryId, msg.Accept)
	})
}

func (s *Server) ListSharedStorage(ctx context.Context, req *connect.Request[v1.StorageEmpty]) (*connect.Response[v1.ListSharedStorageResponse], error) {
	return storageCall(s, ctx, req, func(actor string, _ *v1.StorageEmpty) (*v1.ListSharedStorageResponse, error) {
		items, err := s.Blobs.ListShared(ctx, actor)
		result := &v1.ListSharedStorageResponse{}
		for _, item := range items {
			result.Entries = append(result.Entries, storageShare(item))
		}
		return result, err
	})
}

func (s *Server) ListSharedStorageChildren(ctx context.Context, req *connect.Request[v1.SharedStoragePath]) (*connect.Response[v1.ListSharedStorageChildrenResponse], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.SharedStoragePath) (*v1.ListSharedStorageChildrenResponse, error) {
		name := msg.Path
		if name == "" {
			name = "/"
		}
		entries, err := s.Blobs.SharedList(ctx, actor, msg.EntryId, name)
		result := &v1.ListSharedStorageChildrenResponse{}
		for _, entry := range entries {
			result.Entries = append(result.Entries, &v1.SharedStorageFile{
				Path: entry.Path, Name: path.Base(entry.Path), Directory: entry.Mode.IsDir(),
				Size: entry.Size, ModifiedAt: entry.Modified.UnixMilli(),
			})
		}
		return result, err
	})
}

func (s *Server) EnableSharedSkill(ctx context.Context, req *connect.Request[v1.EnableSharedSkillRequest]) (*connect.Response[v1.StorageEmpty], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.EnableSharedSkillRequest) (*v1.StorageEmpty, error) {
		return &v1.StorageEmpty{}, s.Blobs.EnableSharedSkill(ctx, actor, msg.EntryId, msg.Version)
	})
}

func (s *Server) WatchStorageShares(ctx context.Context, req *connect.Request[v1.WatchStorageSharesRequest], stream *connect.ServerStream[v1.StorageShareActivity]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	err = s.Blobs.WatchShareActivity(ctx, account.ID, req.Msg.After, func(sequence int64) error {
		if _, err := s.account(ctx, req.Header()); err != nil {
			return err
		}
		return stream.Send(&v1.StorageShareActivity{Sequence: sequence})
	})
	return s.storageRPCError(ctx, err)
}

func (s *Server) WatchStorageEntry(ctx context.Context, req *connect.Request[v1.WatchStorageEntryRequest], stream *connect.ServerStream[v1.StorageEntryChanges]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	err = s.Blobs.WatchNode(ctx, account.ID, req.Msg.EntryId, req.Msg.After, func(batch blob.StorageChanges) error {
		if _, err := s.account(ctx, req.Header()); err != nil {
			return err
		}
		result := &v1.StorageEntryChanges{Sequence: batch.Sequence, Reset_: batch.Reset}
		for _, change := range batch.Changes {
			result.Changes = append(result.Changes, &v1.StorageEntryChange{
				Sequence: change.Sequence, EntryId: change.NodeID, Path: change.Path, PreviousPath: change.PreviousPath,
				Operation: change.Operation, Revision: change.Revision, MetaRevision: change.MetaRevision,
			})
		}
		return stream.Send(result)
	})
	return s.storageRPCError(ctx, err)
}

func (s *Server) storageRPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if errors.Is(err, blob.ErrVersionConflict) {
		return publicConnectError(connect.CodeAborted, "file_conflict", "The content has changed. Reload it and try again")
	}
	var rpcErr *connect.Error
	if errors.As(err, &rpcErr) {
		return err
	}
	return s.rpcError(ctx, err)
}

func (s *Server) sharedStorageFile(c *echo.Context) error {
	id := c.Param("id")
	s.libraryAuth(func(w http.ResponseWriter, r *http.Request, actor string) {
		ctx := r.Context()
		args := r.URL.Query()
		name := args.Get("path")
		if name == "" {
			name = "/"
		}
		var err error
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			content, err := s.Blobs.SharedDownloadMetadata(ctx, actor, id, name)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			s.serveTransferContent(w, r, content, "application/octet-stream", attachmentDisposition("", path.Base(content.Path)))
			return
		case http.MethodPut:
			var revision string
			if value := r.Header.Get("If-Match"); value != "" {
				revision, err = parseLibraryRevision(value)
				if err != nil {
					s.libraryError(w, r, err)
					return
				}
			}
			revision, err = s.Blobs.SharedWriteStream(ctx, actor, id, name, r.Body, 0600, false, revision != "", revision)
			if err == nil {
				w.Header().Set("ETag", `"`+revision+`"`)
			}
		case http.MethodPost:
			if target := args.Get("to"); target != "" {
				err = s.Blobs.SharedRename(ctx, actor, id, name, target, false)
			} else {
				err = s.Blobs.SharedMkdir(ctx, actor, id, name, 0755, false)
			}
		case http.MethodDelete:
			err = s.Blobs.SharedRemove(ctx, actor, id, name, args.Get("recursive") == "1")
		}
		if errors.Is(err, blob.ErrVersionConflict) {
			apperror.WriteHTTP(w, http.StatusPreconditionFailed, "file_conflict", "The file has changed. Reload it before saving")
			return
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}).ServeHTTP(c.Response(), c.Request())
	return nil
}
