package devicesapi

import (
	"context"
	"net/http"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/api"
	"clara/internal/selected/cloud/cloud/endpoint"
	device "clara/internal/selected/devices/cloud"
	"connectrpc.com/connect"
)

type DevicesAPI struct{ *endpoint.Context }

func (s DevicesAPI) SearchDevices(ctx context.Context, req *connect.Request[v1.SearchDevicesRequest]) (*connect.Response[v1.SearchDevicesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	devices, cursor, err := s.Devices.SearchReferences(ctx, account.ID, req.Msg.Query, req.Msg.Cursor, int(req.Msg.Limit))
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.SearchDevicesResponse{NextCursor: cursor}
	msg.Devices = endpoint.AppendMapped(msg.Devices, devices, chatapi.AsComposerDevice)
	return connect.NewResponse(msg), nil
}

func (s DevicesAPI) ListDevices(ctx context.Context, req *connect.Request[v1.ListDevicesRequest]) (*connect.Response[v1.ListDevicesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.listDevices(ctx, account.ID, false, account.Disabled)
}

func (s DevicesAPI) listDevices(ctx context.Context, accountID string, admin, disabled bool) (*connect.Response[v1.ListDevicesResponse], error) {
	msg := &v1.ListDevicesResponse{SshEnabled: s.Devices.SSHEnabled()}
	if msg.SshEnabled || admin {
		listSSH := s.Devices.ListWithKeys
		if admin {
			listSSH = s.Devices.SSHConfiguration
		}
		list, keys, err := listSSH(ctx, accountID)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		msg.SshKeys = endpoint.AppendMapped(msg.SshKeys, keys, sshKeyMessage)
		if len(msg.SshKeys) > 0 {
			msg.PublicKey = msg.SshKeys[0].PublicKey
		}
		for _, value := range list {
			msg.Devices = append(msg.Devices, &v1.Device{
				Alias: value.Alias, Address: value.Address, Username: value.Username,
				Fingerprint: value.Fingerprint, Enabled: value.Enabled, CheckedAt: value.CheckedAt,
				Connected: value.Connected, KeyId: value.KeyID, JumpAlias: &value.JumpAlias,
				ProbeFailure: value.ProbeFailure, ProbeFailureAlias: value.ProbeFailureAlias,
				Status: connectionMessage(s.Devices.SSHStatus(value, !disabled)),
			})
		}
	}
	desktops, err := s.Devices.Desktops(ctx, accountID)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	for _, d := range desktops {
		msg.DesktopDevices = append(msg.DesktopDevices, &v1.DesktopDevice{Id: d.ID, Name: d.Name, Platform: d.Platform, Online: d.Online, Enabled: d.Enabled, LastSeenAt: d.LastSeenAt, SessionId: d.SessionID})
	}
	if s.Agents != nil {
		windows, err := s.Agents.Terminals.List(ctx, accountID)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		for _, w := range windows {
			item := &v1.HostedTerminal{Id: w.ID, Scheme: w.Scheme, Alias: w.Alias, Number: int32(w.Number), Status: w.Status}
			if chat := w.Edges.Conversation; chat != nil {
				item.Locked = chat.Locked
				if !admin && !chat.Locked {
					item.Name, item.ConversationTitle = w.Name, chat.Title
				}
			} else {
				item.Status = "closing"
			}
			msg.Terminals = append(msg.Terminals, item)
		}
	}
	return connect.NewResponse(msg), nil
}

func (s DevicesAPI) CloseHostedTerminal(ctx context.Context, req *connect.Request[v1.CloseHostedTerminalRequest]) (*connect.Response[v1.CloseHostedTerminalResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	pending, err := s.Agents.Terminals.Close(ctx, account.ID, req.Msg.Id)
	return endpoint.Response(&v1.CloseHostedTerminalResponse{PendingClose: pending}, chatapi.ChatAPI{Context: s.Context}.TerminalError(ctx, err))
}

func (s DevicesAPI) RemovePendingTerminalClose(ctx context.Context, req *connect.Request[v1.RemovePendingTerminalCloseRequest]) (*connect.Response[v1.RemovePendingTerminalCloseResponse], error) {
	return endpoint.AccountAction[v1.RemovePendingTerminalCloseResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Terminals.RemovePendingClose(ctx, accountID, req.Msg.Id)
	})
}

func (s DevicesAPI) sshAccount(ctx context.Context, header http.Header) (string, error) {
	account, err := s.Account(ctx, header)
	if err != nil {
		return "", err
	}
	if !s.Devices.SSHEnabled() {
		return "", s.RPCError(ctx, device.ErrSSHDisabled)
	}
	return account.ID, nil
}

func (s DevicesAPI) PutDevice(ctx context.Context, req *connect.Request[v1.PutDeviceRequest]) (*connect.Response[v1.PutDeviceResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.putDevice(ctx, accountID, req.Msg.Device, req.Msg.CreateOnly)
}

func (s DevicesAPI) putDevice(ctx context.Context, accountID string, value *v1.Device, createOnly bool) (*connect.Response[v1.PutDeviceResponse], error) {
	if value == nil {
		return nil, s.RPCError(ctx, device.ErrInvalid)
	}
	err := s.Devices.Put(ctx, device.Config{
		AccountID: accountID, Alias: value.Alias, Address: value.Address, Username: value.Username,
		Fingerprint: value.Fingerprint, Enabled: value.Enabled, KeyID: value.KeyId,
		JumpAlias: value.GetJumpAlias(), PreserveJump: value.JumpAlias == nil,
		CreateOnly: createOnly,
	})
	return endpoint.Response(&v1.PutDeviceResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) SetDeviceEnabled(ctx context.Context, req *connect.Request[v1.SetDeviceEnabledRequest]) (*connect.Response[v1.SetDeviceEnabledResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.SetEnabled(ctx, accountID, req.Msg.Alias, req.Msg.Enabled)
	return endpoint.Response(&v1.SetDeviceEnabledResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) DeleteDevice(ctx context.Context, req *connect.Request[v1.DeleteDeviceRequest]) (*connect.Response[v1.DeleteDeviceResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.Delete(ctx, accountID, req.Msg.Alias)
	return endpoint.Response(&v1.DeleteDeviceResponse{}, s.RPCError(ctx, err))
}

func (s DevicesAPI) ProbeDevice(ctx context.Context, req *connect.Request[v1.ProbeDeviceRequest]) (*connect.Response[v1.ProbeDeviceResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.probeDevice(ctx, accountID, req.Msg.Alias)
}

func (s DevicesAPI) probeDevice(ctx context.Context, accountID, alias string) (*connect.Response[v1.ProbeDeviceResponse], error) {
	connected, failure, failureAlias, err := s.Devices.Probe(ctx, accountID, alias)
	return endpoint.Response(&v1.ProbeDeviceResponse{Connected: connected, Failure: failure, FailureAlias: failureAlias}, s.RPCError(ctx, err))
}

func (s DevicesAPI) CreateSSHKey(ctx context.Context, req *connect.Request[v1.CreateSSHKeyRequest]) (*connect.Response[v1.CreateSSHKeyResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.createSSHKey(ctx, accountID, req.Msg.Name)
}

func (s DevicesAPI) createSSHKey(ctx context.Context, accountID, name string) (*connect.Response[v1.CreateSSHKeyResponse], error) {
	key, err := s.Devices.CreateKey(ctx, accountID, name)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return connect.NewResponse(&v1.CreateSSHKeyResponse{Key: sshKeyMessage(key)}), nil
}

func (s DevicesAPI) DeleteSSHKey(ctx context.Context, req *connect.Request[v1.DeleteSSHKeyRequest]) (*connect.Response[v1.DeleteSSHKeyResponse], error) {
	accountID, err := s.sshAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Devices.DeleteKey(ctx, accountID, req.Msg.Id)
	return endpoint.Response(&v1.DeleteSSHKeyResponse{}, s.RPCError(ctx, err))
}

func sshKeyMessage(value *ent.SSHKey) *v1.SSHKey {
	return &v1.SSHKey{Id: value.ID, Name: value.Name, PublicKey: value.PublicKey, Fingerprint: value.Fingerprint, CreatedAt: value.CreatedAt}
}

func (s DevicesAPI) RenameDesktopDevice(ctx context.Context, req *connect.Request[v1.RenameDesktopDeviceRequest]) (*connect.Response[v1.RenameDesktopDeviceResponse], error) {
	return endpoint.AccountAction[v1.RenameDesktopDeviceResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Devices.RenameDesktop(ctx, accountID, req.Msg.Id, req.Msg.Name)
	})
}

func (s DevicesAPI) SetDesktopDeviceEnabled(ctx context.Context, req *connect.Request[v1.SetDesktopDeviceEnabledRequest]) (*connect.Response[v1.SetDesktopDeviceEnabledResponse], error) {
	return endpoint.AccountAction[v1.SetDesktopDeviceEnabledResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Devices.SetDesktopEnabled(ctx, accountID, req.Msg.Id, req.Msg.Enabled)
	})
}
