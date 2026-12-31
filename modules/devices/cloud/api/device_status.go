package devicesapi

import (
	"context"
	"slices"

	"clara/ent/cloud/account"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/hostedterminal"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	device "clara/internal/selected/devices/cloud"
	"connectrpc.com/connect"
)

func (s DevicesAPI) GetDeviceStatus(ctx context.Context, req *connect.Request[v1.GetDeviceStatusRequest]) (*connect.Response[v1.GetDeviceStatusResponse], error) {
	owner, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return s.deviceStatus(ctx, owner.ID, req.Msg.Kind, req.Msg.Id, true)
}

func (s DevicesAPI) AdminGetDeviceStatus(ctx context.Context, req *connect.Request[v1.AdminGetDeviceStatusRequest]) (*connect.Response[v1.GetDeviceStatusResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	owner, err := s.Auth.DB.Account.Query().Where(account.IDEQ(req.Msg.AccountId)).Select(account.FieldDisabled).Only(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	if owner.Disabled {
		return nil, s.RPCError(ctx, auth.ErrInactive)
	}
	return s.deviceStatus(device.WithAdminActor(ctx, actor), owner.ID, req.Msg.Kind, req.Msg.Id, actor.Identity == owner.ID)
}

func (s DevicesAPI) deviceStatus(ctx context.Context, owner, kind, id string, details bool) (*connect.Response[v1.GetDeviceStatusResponse], error) {
	status, err := s.Devices.Status(ctx, owner, kind, id)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	activity, err := s.deviceActivity(ctx, owner, kind, id, details)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.GetDeviceStatusResponse{
		Connection:    connectionMessage(status),
		SpecSampledAt: status.SpecSampledAt, SampledAt: status.SampledAt, Reason: status.Reason, Missing: status.Missing, Activity: activity,
	}
	if spec := status.Spec; spec != nil {
		msg.Spec = &v1.DeviceSpec{Os: spec.OS, Arch: spec.Arch, Hostname: spec.Hostname, Volume: spec.Volume,
			Cpus: spec.CPUs, MemoryBytes: spec.MemoryBytes, DiskBytes: spec.DiskBytes}
	}
	if usage := status.Usage; usage != nil {
		msg.Usage = &v1.DeviceUsage{CpuPercent: usage.CPUPercent, MemoryPercent: usage.MemoryPercent, DiskPercent: usage.DiskPercent, Load_1: usage.Load1}
	}
	return connect.NewResponse(msg), nil
}

func connectionMessage(d device.Status) *v1.DeviceConnection {
	return &v1.DeviceConnection{Name: d.Name, Enabled: d.Enabled, State: d.State, LastSeenAt: d.LastSeenAt, CheckedAt: d.CheckedAt}
}

func (s DevicesAPI) deviceActivity(ctx context.Context, owner, kind, id string, details bool) (*v1.DeviceActivity, error) {
	scheme := kind
	if kind == "desktop" {
		scheme = "device"
	}
	count, err := s.Auth.DB.HostedTerminal.Query().Where(hostedterminal.AccountIDEQ(owner), hostedterminal.SchemeEQ(scheme),
		hostedterminal.AliasEQ(id), hostedterminal.ConversationIDNotNil()).Count(ctx)
	if err != nil {
		return nil, err
	}
	active := s.Devices.ActiveConversations(owner, kind, id)
	result := &v1.DeviceActivity{TerminalCount: uint64(count), RunningCount: uint64(len(active))}
	if !details {
		return result, nil
	}
	// Bound SQL parameters per query, keeping the full set of conversations.
	for batch := range slices.Chunk(active, 200) {
		ids := make([]string, len(batch))
		directories := make(map[string][]string, len(batch))
		for i, link := range batch {
			ids[i] = link.ID
			directories[link.ID] = link.Directories
		}
		chats, err := s.Auth.DB.Conversation.Query().Where(conversation.AccountIDEQ(owner), conversation.IDIn(ids...)).
			Select(conversation.FieldTitle, conversation.FieldTemporary, conversation.FieldLocked).Order(conversation.ByID()).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, chat := range chats {
			item := &v1.DeviceConversation{Id: chat.ID, Locked: chat.Locked, Temporary: chat.Temporary}
			if !chat.Locked && !chat.Temporary {
				item.Title, item.Directories = chat.Title, directories[chat.ID]
			}
			result.Conversations = append(result.Conversations, item)
		}
	}
	return result, nil
}
