package rpc

import (
	"cmp"
	"context"
	"net/http"
	"path"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/storage/cloud"
	"clara/internal/transport"
	"connectrpc.com/connect"
	"github.com/samber/do/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type Handler struct {
	transport.Host
	Blobs *blob.Store
}

func New(h transport.Host) *Handler {
	return &Handler{Host: h, Blobs: do.MustInvoke[*blob.Store](h.Services)}
}
func Register(h transport.Host, options ...connect.HandlerOption) (string, http.Handler, protoreflect.ServiceDescriptor) {
	prefix, handler := cloudv1connect.NewAccountStorageServiceHandler(New(h), options...)
	return prefix, handler, v1.File_cloud_v1_account_storage_proto.Services().ByName("AccountStorageService")
}

var _ cloudv1connect.AccountStorageServiceHandler = (*Handler)(nil)

func storageCall[Req, Res any](s *Handler, ctx context.Context, req *connect.Request[Req], run func(string, *Req) (*Res, error)) (*connect.Response[Res], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := run(account.ID, req.Msg)
	return transport.Response(value, s.StorageError(ctx, err))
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
	case value.Kind == "page" || value.Kind == "skill" || value.Kind == "sticker":
		kind = value.Kind
	case value.Directory:
		kind = "folder"
	}
	return &v1.StorageShare{
		EntryId: value.ID, Name: value.Name, OwnerName: value.OwnerName, Role: value.Role,
		Directory: value.Directory, Kind: kind,
	}
}

func (s *Handler) ListStorageMembers(ctx context.Context, req *connect.Request[v1.StorageEntryKey]) (*connect.Response[v1.ListStorageMembersResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	members, err := s.Blobs.ListMembers(ctx, account.ID, req.Msg.EntryId)
	if err != nil {
		return nil, s.StorageError(ctx, err)
	}
	result := &v1.ListStorageMembersResponse{Members: []*v1.StorageMember{{
		AccountId: account.ID, Name: account.EffectiveDisplayName(), Email: account.Email, Role: "owner",
	}}}
	for _, item := range members {
		result.Members = append(result.Members, storageMember(item))
	}
	return connect.NewResponse(result), nil
}

func (s *Handler) UpdateStorageMember(ctx context.Context, req *connect.Request[v1.UpdateStorageMemberRequest]) (*connect.Response[v1.StorageMember], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.UpdateStorageMemberRequest) (*v1.StorageMember, error) {
		member, err := s.Blobs.UpdateMember(ctx, actor, msg.EntryId, msg.AccountId, msg.Role)
		return storageMember(member), err
	})
}

func (s *Handler) RemoveStorageMember(ctx context.Context, req *connect.Request[v1.StorageMemberKey]) (*connect.Response[v1.StorageEmpty], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.StorageMemberKey) (*v1.StorageEmpty, error) {
		return &v1.StorageEmpty{}, s.Blobs.RemoveMember(ctx, actor, msg.EntryId, msg.AccountId)
	})
}

func (s *Handler) ListSharedStorage(ctx context.Context, req *connect.Request[v1.StorageEmpty]) (*connect.Response[v1.ListSharedStorageResponse], error) {
	return storageCall(s, ctx, req, func(actor string, _ *v1.StorageEmpty) (*v1.ListSharedStorageResponse, error) {
		items, err := s.Blobs.ListShared(ctx, actor)
		result := &v1.ListSharedStorageResponse{}
		for _, item := range items {
			result.Entries = append(result.Entries, storageShare(item))
		}
		return result, err
	})
}

func (s *Handler) ListSharedStorageChildren(ctx context.Context, req *connect.Request[v1.SharedStoragePath]) (*connect.Response[v1.ListSharedStorageChildrenResponse], error) {
	return storageCall(s, ctx, req, func(actor string, msg *v1.SharedStoragePath) (*v1.ListSharedStorageChildrenResponse, error) {
		name := cmp.Or(msg.Path, "/")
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

func (s *Handler) WatchStorageShares(ctx context.Context, req *connect.Request[v1.WatchStorageSharesRequest], stream *connect.ServerStream[v1.StorageShareActivity]) error {
	return s.StreamStorageShares(ctx, req, stream.Send)
}

func (s *Handler) StreamStorageShares(ctx context.Context, req *connect.Request[v1.WatchStorageSharesRequest], send func(*v1.StorageShareActivity) error) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	validate := func() error {
		_, err := s.Account(ctx, req.Header())
		return err
	}
	err = s.Blobs.WatchShareActivity(ctx, account.ID, req.Msg.After, validate, func(sequence int64) error {
		if err := validate(); err != nil {
			return err
		}
		return send(&v1.StorageShareActivity{Sequence: sequence})
	})
	return s.StorageError(ctx, err)
}

func (s *Handler) WatchStorageEntry(ctx context.Context, req *connect.Request[v1.WatchStorageEntryRequest], stream *connect.ServerStream[v1.StorageEntryChanges]) error {
	return s.StreamStorageEntry(ctx, req, stream.Send)
}

func (s *Handler) StreamStorageEntry(ctx context.Context, req *connect.Request[v1.WatchStorageEntryRequest], send func(*v1.StorageEntryChanges) error) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	validate := func() error {
		_, err := s.Account(ctx, req.Header())
		return err
	}
	err = s.Blobs.WatchNode(ctx, account.ID, req.Msg.EntryId, req.Msg.After, validate, func(batch blob.StorageChanges) error {
		if err := validate(); err != nil {
			return err
		}
		result := &v1.StorageEntryChanges{Sequence: batch.Sequence, Reset_: batch.Reset}
		for _, change := range batch.Changes {
			result.Changes = append(result.Changes, &v1.StorageEntryChange{
				Sequence: change.Sequence, EntryId: change.NodeID, Path: change.Path, PreviousPath: change.PreviousPath,
				Operation: change.Operation, Revision: change.Revision, MetaRevision: change.MetaRevision,
			})
		}
		return send(result)
	})
	return s.StorageError(ctx, err)
}
