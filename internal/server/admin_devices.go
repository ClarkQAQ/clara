package server

import (
	"context"
	"net/http"

	"clara/ent/cloud/account"
	"clara/internal/auth"
	"clara/internal/device"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) AdminListDevices(ctx context.Context, req *connect.Request[v1.AdminListDevicesRequest]) (*connect.Response[v1.ListDevicesResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	owner, err := s.Auth.DB.Account.Query().Where(account.IDEQ(req.Msg.AccountId)).Select(account.FieldDisabled).Only(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return s.listDevices(ctx, owner.ID, true, owner.Disabled)
}

func (s *Server) deviceAdmin(ctx context.Context, header http.Header) (context.Context, error) {
	actor, err := s.adminActor(ctx, header)
	if err != nil {
		return nil, err
	}
	return device.WithAdminActor(ctx, actor), nil
}

func (s *Server) AdminCloseHostedTerminal(ctx context.Context, req *connect.Request[v1.AdminCloseHostedTerminalRequest]) (*connect.Response[v1.CloseHostedTerminalResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	pending, err := s.Agents.Terminals.Close(ctx, req.Msg.AccountId, req.Msg.Id)
	return response(&v1.CloseHostedTerminalResponse{PendingClose: pending}, s.terminalError(ctx, err))
}

func (s *Server) AdminRemovePendingTerminalClose(ctx context.Context, req *connect.Request[v1.AdminRemovePendingTerminalCloseRequest]) (*connect.Response[v1.RemovePendingTerminalCloseResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.Terminals.RemovePendingClose(ctx, req.Msg.AccountId, req.Msg.Id)
	return response(&v1.RemovePendingTerminalCloseResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminPutDevice(ctx context.Context, req *connect.Request[v1.AdminPutDeviceRequest]) (*connect.Response[v1.PutDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.putDevice(ctx, req.Msg.AccountId, req.Msg.Device, req.Msg.CreateOnly)
}

func (s *Server) AdminSetDeviceEnabled(ctx context.Context, req *connect.Request[v1.AdminSetDeviceEnabledRequest]) (*connect.Response[v1.SetDeviceEnabledResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetEnabled(ctx, req.Msg.AccountId, req.Msg.Alias, req.Msg.Enabled)
	return response(&v1.SetDeviceEnabledResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminDeleteDevice(ctx context.Context, req *connect.Request[v1.AdminDeleteDeviceRequest]) (*connect.Response[v1.DeleteDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.Delete(ctx, req.Msg.AccountId, req.Msg.Alias)
	return response(&v1.DeleteDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminProbeDevice(ctx context.Context, req *connect.Request[v1.AdminProbeDeviceRequest]) (*connect.Response[v1.ProbeDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if !s.Devices.SSHEnabled() {
		return nil, s.rpcError(ctx, device.ErrSSHDisabled)
	}
	owner, err := s.Auth.DB.Account.Query().Where(account.IDEQ(req.Msg.AccountId)).Select(account.FieldDisabled).Only(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	if owner.Disabled {
		return nil, s.rpcError(ctx, auth.ErrInactive)
	}
	return s.probeDevice(ctx, req.Msg.AccountId, req.Msg.Alias)
}

func (s *Server) AdminCreateSSHKey(ctx context.Context, req *connect.Request[v1.AdminCreateSSHKeyRequest]) (*connect.Response[v1.CreateSSHKeyResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.createSSHKey(ctx, req.Msg.AccountId, req.Msg.Name)
}

func (s *Server) AdminDeleteSSHKey(ctx context.Context, req *connect.Request[v1.AdminDeleteSSHKeyRequest]) (*connect.Response[v1.DeleteSSHKeyResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.DeleteKey(ctx, req.Msg.AccountId, req.Msg.Id)
	return response(&v1.DeleteSSHKeyResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminRenameDesktopDevice(ctx context.Context, req *connect.Request[v1.AdminRenameDesktopDeviceRequest]) (*connect.Response[v1.RenameDesktopDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.RenameDesktop(ctx, req.Msg.AccountId, req.Msg.Id, req.Msg.Name)
	return response(&v1.RenameDesktopDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminSetDesktopDeviceEnabled(ctx context.Context, req *connect.Request[v1.AdminSetDesktopDeviceEnabledRequest]) (*connect.Response[v1.SetDesktopDeviceEnabledResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetDesktopEnabled(ctx, req.Msg.AccountId, req.Msg.Id, req.Msg.Enabled)
	return response(&v1.SetDesktopDeviceEnabledResponse{}, s.rpcError(ctx, err))
}

func (s *Server) AdminRevokeDesktopDevice(ctx context.Context, req *connect.Request[v1.AdminRevokeDesktopDeviceRequest]) (*connect.Response[v1.RevokeSessionResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Auth.RevokeDesktopSession(ctx, actor, req.Msg.AccountId, req.Msg.SessionId)
	if err == nil {
		s.Devices.CheckDesktops(ctx, req.Msg.AccountId)
	}
	return response(&v1.RevokeSessionResponse{}, s.rpcError(ctx, err))
}
