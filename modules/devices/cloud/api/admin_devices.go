package devicesapi

import (
	"context"
	"net/http"

	"clara/ent/cloud/account"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/chat/cloud/api"
	"clara/internal/selected/cloud/cloud/endpoint"
	device "clara/internal/selected/devices/cloud"
	"connectrpc.com/connect"
)

func (s DevicesAPI) AdminListDevices(ctx context.Context, req *connect.Request[v1.AdminListDevicesRequest]) (*connect.Response[v1.ListDevicesResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	owner, err := s.Auth.DB.Account.Query().Where(account.IDEQ(req.Msg.AccountId)).Select(account.FieldDisabled).Only(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return s.listDevices(ctx, owner.ID, true, owner.Disabled)
}

func (s DevicesAPI) deviceAdmin(ctx context.Context, header http.Header) (context.Context, error) {
	actor, err := s.AdminActor(ctx, header)
	if err != nil {
		return nil, err
	}
	return device.WithAdminActor(ctx, actor), nil
}

func (s DevicesAPI) AdminCloseHostedTerminal(ctx context.Context, req *connect.Request[v1.AdminCloseHostedTerminalRequest]) (*connect.Response[v1.CloseHostedTerminalResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	pending, err := s.Agents.Terminals.Close(ctx, req.Msg.AccountId, req.Msg.Id)
	return endpoint.Response(&v1.CloseHostedTerminalResponse{PendingClose: pending}, chatapi.ChatAPI{Context: s.Context}.TerminalError(ctx, err))
}

func (s DevicesAPI) AdminRemovePendingTerminalClose(ctx context.Context, req *connect.Request[v1.AdminRemovePendingTerminalCloseRequest]) (*connect.Response[v1.RemovePendingTerminalCloseResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.Terminals.RemovePendingClose(ctx, req.Msg.AccountId, req.Msg.Id)
	return endpoint.Response(&v1.RemovePendingTerminalCloseResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminPutDevice(ctx context.Context, req *connect.Request[v1.AdminPutDeviceRequest]) (*connect.Response[v1.PutDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.putDevice(ctx, req.Msg.AccountId, req.Msg.Device, req.Msg.CreateOnly)
}

func (s DevicesAPI) AdminSetDeviceEnabled(ctx context.Context, req *connect.Request[v1.AdminSetDeviceEnabledRequest]) (*connect.Response[v1.SetDeviceEnabledResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetEnabled(ctx, req.Msg.AccountId, req.Msg.Alias, req.Msg.Enabled)
	return endpoint.Response(&v1.SetDeviceEnabledResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminDeleteDevice(ctx context.Context, req *connect.Request[v1.AdminDeleteDeviceRequest]) (*connect.Response[v1.DeleteDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.Delete(ctx, req.Msg.AccountId, req.Msg.Alias)
	return endpoint.Response(&v1.DeleteDeviceResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminProbeDevice(ctx context.Context, req *connect.Request[v1.AdminProbeDeviceRequest]) (*connect.Response[v1.ProbeDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if !s.Devices.SSHEnabled() {
		return nil, s.RPCError(ctx, device.ErrSSHDisabled)
	}
	owner, err := s.Auth.DB.Account.Query().Where(account.IDEQ(req.Msg.AccountId)).Select(account.FieldDisabled).Only(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	if owner.Disabled {
		return nil, s.RPCError(ctx, auth.ErrInactive)
	}
	return s.probeDevice(ctx, req.Msg.AccountId, req.Msg.Alias)
}

func (s DevicesAPI) AdminCreateSSHKey(ctx context.Context, req *connect.Request[v1.AdminCreateSSHKeyRequest]) (*connect.Response[v1.CreateSSHKeyResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.createSSHKey(ctx, req.Msg.AccountId, req.Msg.Name)
}

func (s DevicesAPI) AdminDeleteSSHKey(ctx context.Context, req *connect.Request[v1.AdminDeleteSSHKeyRequest]) (*connect.Response[v1.DeleteSSHKeyResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.DeleteKey(ctx, req.Msg.AccountId, req.Msg.Id)
	return endpoint.Response(&v1.DeleteSSHKeyResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminRenameDesktopDevice(ctx context.Context, req *connect.Request[v1.AdminRenameDesktopDeviceRequest]) (*connect.Response[v1.RenameDesktopDeviceResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.RenameDesktop(ctx, req.Msg.AccountId, req.Msg.Id, req.Msg.Name)
	return endpoint.Response(&v1.RenameDesktopDeviceResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminSetDesktopDeviceEnabled(ctx context.Context, req *connect.Request[v1.AdminSetDesktopDeviceEnabledRequest]) (*connect.Response[v1.SetDesktopDeviceEnabledResponse], error) {
	ctx, err := s.deviceAdmin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetDesktopEnabled(ctx, req.Msg.AccountId, req.Msg.Id, req.Msg.Enabled)
	return endpoint.Response(&v1.SetDesktopDeviceEnabledResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) AdminRevokeDesktopDevice(ctx context.Context, req *connect.Request[v1.AdminRevokeDesktopDeviceRequest]) (*connect.Response[v1.RevokeSessionResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Auth.RevokeDesktopSession(ctx, actor, req.Msg.AccountId, req.Msg.SessionId)
	if err == nil {
		s.Devices.CheckDesktops(ctx, req.Msg.AccountId)
	}
	return endpoint.Response(&v1.RevokeSessionResponse{}, s.RPCError(ctx, err))
}
