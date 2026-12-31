package endpoint

import (
	"context"

	ent "clara/ent/cloud"
	audit "clara/internal/selected/audit/cloud"
	"connectrpc.com/connect"
)

func (s *Context) Admin(ctx context.Context, header interface{ Get(string) string }) (*ent.Account, error) {
	account, err := s.LiveAccount(ctx, header)
	if err != nil {
		return account, err
	}
	if !account.Admin {
		return account, PublicConnectError(connect.CodePermissionDenied, "admin_required", "Administrator privileges are required")
	}
	return account, nil
}

func (s *Context) AdminActor(ctx context.Context, header interface{ Get(string) string }) (audit.Actor, error) {
	value, err := s.Admin(ctx, header)
	if err != nil {
		return audit.Actor{}, err
	}
	actor, err := s.Auth.Actor(ctx, header.Get("Authorization"), value.ID)
	return actor, s.RPCError(ctx, err)
}
