package server

import (
	"context"

	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/secret"
	"connectrpc.com/connect"
)

var _ cloudv1connect.SharingServiceHandler = (*Server)(nil)

func shareTarget(value *v1.ShareTarget) blob.ShareTarget {
	return blob.ShareTarget{EntryID: value.GetEntryId(), SpaceID: value.GetSpaceId()}
}

func shareOptions(value *v1.ShareLinkOptions) blob.ShareLinkOptions {
	return blob.ShareLinkOptions{Role: value.GetRole(), MaxAccounts: value.GetMaxAccounts(), ExpiresAt: value.GetExpiresAt()}
}

func shareLink(value blob.ShareLink) *v1.ShareLink {
	return &v1.ShareLink{
		Id: value.ID, Token: value.Token, Role: value.Role, MaxAccounts: value.MaxAccounts,
		ExpiresAt: value.ExpiresAt, UsedAccounts: value.UsedAccounts, Status: value.Status,
	}
}

func sharePreview(value blob.ShareLinkPreview) *v1.ShareLinkPreview {
	return &v1.ShareLinkPreview{
		Status: value.Status, Name: value.Name, Kind: value.Kind, OwnerName: value.OwnerName, Role: value.Role,
		EntryId: value.EntryID, SpaceId: value.SpaceID,
	}
}

func sharingResponse[T any](s *Server, ctx context.Context, value *T, err error) (*connect.Response[T], error) {
	if err != nil {
		return nil, s.storageRPCError(ctx, err)
	}
	result := connect.NewResponse(value)
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) CreateShareLink(ctx context.Context, req *connect.Request[v1.CreateShareLinkRequest]) (*connect.Response[v1.ShareLink], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	link, err := s.Blobs.CreateShareLink(ctx, account.ID, shareTarget(req.Msg.Target), shareOptions(req.Msg.Options), box)
	return sharingResponse(s, ctx, shareLink(link), err)
}

func (s *Server) ListShareLinks(ctx context.Context, req *connect.Request[v1.ShareTarget]) (*connect.Response[v1.ListShareLinksResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	links, err := s.Blobs.ListShareLinks(ctx, account.ID, shareTarget(req.Msg), box)
	result := &v1.ListShareLinksResponse{}
	for _, link := range links {
		result.Links = append(result.Links, shareLink(link))
	}
	return sharingResponse(s, ctx, result, err)
}

func (s *Server) UpdateShareLink(ctx context.Context, req *connect.Request[v1.UpdateShareLinkRequest]) (*connect.Response[v1.ShareLink], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	link, err := s.Blobs.UpdateShareLink(ctx, account.ID, shareTarget(req.Msg.Target), req.Msg.LinkId, shareOptions(req.Msg.Options), box)
	return sharingResponse(s, ctx, shareLink(link), err)
}

func (s *Server) RevokeShareLink(ctx context.Context, req *connect.Request[v1.ShareLinkKey]) (*connect.Response[v1.ShareLinkEmpty], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Blobs.RevokeShareLink(ctx, account.ID, shareTarget(req.Msg.Target), req.Msg.LinkId)
	return sharingResponse(s, ctx, &v1.ShareLinkEmpty{}, err)
}

func (s *Server) PreviewShareLink(ctx context.Context, req *connect.Request[v1.PreviewShareLinkRequest]) (*connect.Response[v1.ShareLinkPreview], error) {
	var actor string
	if req.Header().Get("Authorization") != "" {
		account, err := s.account(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		actor = account.ID
	}
	preview, err := s.Blobs.PreviewShareLink(ctx, actor, req.Msg.Token)
	return sharingResponse(s, ctx, sharePreview(preview), err)
}

func (s *Server) AcceptShareLink(ctx context.Context, req *connect.Request[v1.AcceptShareLinkRequest]) (*connect.Response[v1.ShareLinkPreview], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	preview, err := s.Blobs.AcceptShareLink(ctx, account.ID, req.Msg.Token, req.Msg.ConfirmedRole)
	return sharingResponse(s, ctx, sharePreview(preview), err)
}
