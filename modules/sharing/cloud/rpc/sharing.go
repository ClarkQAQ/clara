package rpc

import (
	"context"
	"net/http"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/secret"
	"clara/internal/selected/sharing/cloud"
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
	prefix, handler := cloudv1connect.NewSharingServiceHandler(New(h), options...)
	return prefix, handler, v1.File_cloud_v1_sharing_proto.Services().ByName("SharingService")
}

var _ cloudv1connect.SharingServiceHandler = (*Handler)(nil)

func shareTarget(value *v1.ShareTarget) sharing.ShareTarget {
	var target sharing.ShareTarget
	value.ProtoReflect().Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if target != (sharing.ShareTarget{}) || f.Kind() != protoreflect.StringKind || f.IsList() {
			target = sharing.ShareTarget{}
			return false
		}
		if f.Name() == "entry_id" {
			target.EntryID = v.String()
		} else {
			target.Field, target.ID = string(f.Name()), v.String()
		}
		return true
	})
	return target
}

func shareOptions(value *v1.ShareLinkOptions) sharing.ShareLinkOptions {
	return sharing.ShareLinkOptions{Role: value.GetRole(), MaxAccounts: value.GetMaxAccounts(), ExpiresAt: value.GetExpiresAt()}
}

func shareLink(value sharing.ShareLink) *v1.ShareLink {
	return &v1.ShareLink{
		Id: value.ID, Token: value.Token, Role: value.Role, MaxAccounts: value.MaxAccounts,
		ExpiresAt: value.ExpiresAt, UsedAccounts: value.UsedAccounts, Status: value.Status,
	}
}

func sharePreview(value sharing.ShareLinkPreview) *v1.ShareLinkPreview {
	out := &v1.ShareLinkPreview{
		Status: value.Status, Name: value.Name, Kind: value.Kind, OwnerName: value.OwnerName, Role: value.Role,
		EntryId: value.EntryID,
	}
	if value.ID != "" {
		m := out.ProtoReflect()
		f := m.Descriptor().Fields().ByName(protoreflect.Name(value.Field))
		if f != nil && f.Kind() == protoreflect.StringKind && !f.IsList() {
			m.Set(f, protoreflect.ValueOfString(value.ID))
		}
	}
	return out
}

func sharingResponse[T any](s *Handler, ctx context.Context, value *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, s.StorageError(ctx, err)
	}
	result := connect.NewResponse(value)
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Handler) CreateShareLink(ctx context.Context, req *connect.Request[v1.CreateShareLinkRequest]) (*connect.Response[v1.ShareLink], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.SecretsConfigKey)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	link, err := s.Blobs.CreateShareLink(ctx, account.ID, shareTarget(req.Msg.Target), shareOptions(req.Msg.Options), box)
	return sharingResponse(s, ctx, shareLink(link), err)
}

func (s *Handler) ListShareLinks(ctx context.Context, req *connect.Request[v1.ShareTarget]) (*connect.Response[v1.ListShareLinksResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.SecretsConfigKey)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	links, err := s.Blobs.ListShareLinks(ctx, account.ID, shareTarget(req.Msg), box)
	result := &v1.ListShareLinksResponse{}
	for _, item := range links {
		result.Links = append(result.Links, shareLink(item))
	}
	return sharingResponse(s, ctx, result, err)
}

func (s *Handler) UpdateShareLink(ctx context.Context, req *connect.Request[v1.UpdateShareLinkRequest]) (*connect.Response[v1.ShareLink], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.SecretsConfigKey)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	link, err := s.Blobs.UpdateShareLink(ctx, account.ID, shareTarget(req.Msg.Target), req.Msg.LinkId, shareOptions(req.Msg.Options), box)
	return sharingResponse(s, ctx, shareLink(link), err)
}

func (s *Handler) RevokeShareLink(ctx context.Context, req *connect.Request[v1.ShareLinkKey]) (*connect.Response[v1.ShareLinkEmpty], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.RevokeShareLink(ctx, account.ID, shareTarget(req.Msg.Target), req.Msg.LinkId)
	return sharingResponse(s, ctx, &v1.ShareLinkEmpty{}, err)
}

func (s *Handler) PreviewShareLink(ctx context.Context, req *connect.Request[v1.PreviewShareLinkRequest]) (*connect.Response[v1.ShareLinkPreview], error) {
	var actor string
	if req.Header().Get("Authorization") != "" {
		account, err := s.Account(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		actor = account.ID
	}
	preview, err := s.Blobs.PreviewShareLink(ctx, actor, req.Msg.Token)
	return sharingResponse(s, ctx, sharePreview(preview), err)
}

func (s *Handler) AcceptShareLink(ctx context.Context, req *connect.Request[v1.AcceptShareLinkRequest]) (*connect.Response[v1.ShareLinkPreview], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	preview, err := s.Blobs.AcceptShareLink(ctx, account.ID, req.Msg.Token, req.Msg.ConfirmedRole)
	return sharingResponse(s, ctx, sharePreview(preview), err)
}
