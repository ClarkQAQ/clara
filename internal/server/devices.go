package server

import (
	"context"

	"clara-cloud/ent"
	"clara-cloud/internal/device"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func (s *Server) ListDevices(ctx context.Context, req *connect.Request[v1.ListDevicesRequest]) (*connect.Response[v1.ListDevicesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	list, keys, err := s.Devices.ListWithKeys(ctx, account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListDevicesResponse{}
	for _, value := range keys {
		msg.SshKeys = append(msg.SshKeys, sshKeyMessage(value))
	}
	if len(msg.SshKeys) > 0 {
		msg.PublicKey = msg.SshKeys[0].PublicKey
	}
	for _, value := range list {
		msg.Devices = append(msg.Devices, &v1.Device{
			Alias: value.Alias, Address: value.Address, Username: value.Username,
			Fingerprint: value.Fingerprint, Enabled: value.Enabled, CheckedAt: value.CheckedAt,
			Connected: value.Connected, KeyId: value.KeyID, JumpAlias: &value.JumpAlias,
			ProbeFailure: value.ProbeFailure, ProbeFailureAlias: value.ProbeFailureAlias,
		})
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) PutDevice(ctx context.Context, req *connect.Request[v1.PutDeviceRequest]) (*connect.Response[v1.PutDeviceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value := req.Msg.Device
	if value == nil {
		return nil, s.rpcError(ctx, device.ErrInvalid)
	}
	err = s.Devices.Put(ctx, device.Config{
		AccountID: account.ID, Alias: value.Alias, Address: value.Address, Username: value.Username,
		Fingerprint: value.Fingerprint, Enabled: value.Enabled, KeyID: value.KeyId,
		JumpAlias: value.GetJumpAlias(), PreserveJump: value.JumpAlias == nil,
		CreateOnly: req.Msg.CreateOnly,
	})
	return response(&v1.PutDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) SetDeviceEnabled(ctx context.Context, req *connect.Request[v1.SetDeviceEnabledRequest]) (*connect.Response[v1.SetDeviceEnabledResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetEnabled(ctx, account.ID, req.Msg.Alias, req.Msg.Enabled)
	return response(&v1.SetDeviceEnabledResponse{}, s.rpcError(ctx, err))
}

func (s *Server) DeleteDevice(ctx context.Context, req *connect.Request[v1.DeleteDeviceRequest]) (*connect.Response[v1.DeleteDeviceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.Delete(ctx, account.ID, req.Msg.Alias)
	return response(&v1.DeleteDeviceResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ProbeDevice(ctx context.Context, req *connect.Request[v1.ProbeDeviceRequest]) (*connect.Response[v1.ProbeDeviceResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	connected, failure, failureAlias, err := s.Devices.Probe(ctx, account.ID, req.Msg.Alias)
	return response(&v1.ProbeDeviceResponse{Connected: connected, Failure: failure, FailureAlias: failureAlias}, s.rpcError(ctx, err))
}

func (s *Server) CreateSSHKey(ctx context.Context, req *connect.Request[v1.CreateSSHKeyRequest]) (*connect.Response[v1.CreateSSHKeyResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	key, err := s.Devices.CreateKey(ctx, account.ID, req.Msg.Name)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return connect.NewResponse(&v1.CreateSSHKeyResponse{Key: sshKeyMessage(key)}), nil
}

func (s *Server) DeleteSSHKey(ctx context.Context, req *connect.Request[v1.DeleteSSHKeyRequest]) (*connect.Response[v1.DeleteSSHKeyResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.DeleteKey(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteSSHKeyResponse{}, s.rpcError(ctx, err))
}

func sshKeyMessage(value *ent.SSHKey) *v1.SSHKey {
	return &v1.SSHKey{Id: value.ID, Name: value.Name, PublicKey: value.PublicKey, Fingerprint: value.Fingerprint, CreatedAt: value.CreatedAt}
}
