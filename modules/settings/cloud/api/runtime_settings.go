package settingsapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/cloud/cloud/endpoint"
	runtimesettings "clara/internal/selected/settings/cloud"
	"connectrpc.com/connect"
)

type SettingsAPI struct{ *endpoint.Context }

func (s SettingsAPI) GetClientLimits(ctx context.Context, req *connect.Request[v1.GetClientLimitsRequest]) (*connect.Response[v1.GetClientLimitsResponse], error) {
	if req.Msg.WebTimeoutsOnly {
		return connect.NewResponse(&v1.GetClientLimitsResponse{Limits: s.Auth.Settings.Limits().WebTimeouts()}), nil
	}
	account, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	limits := s.Auth.Settings.Limits().ClientValues()
	var liveDictation bool
	if s.Agents != nil {
		channels, err := s.Agents.ToolChannels.Available(ctx, account.ID)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		if ch, ok := channels[toolchannel.ASR]; ok {
			liveDictation = ch.Provider == "audiocpp"
			asr := ch.EffectiveLimits()
			limits["asr_bytes"] = int64(asr.ASRBytes)
			limits["asr_seconds"] = int64(asr.ASRSeconds)
		}
	}
	return connect.NewResponse(&v1.GetClientLimitsResponse{Limits: limits, LiveDictation: liveDictation}), nil
}

func (s SettingsAPI) GetRuntimeSettings(ctx context.Context, req *connect.Request[v1.GetRuntimeSettingsRequest]) (*connect.Response[v1.GetRuntimeSettingsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	if s.Auth.Settings == nil {
		return nil, runtimeSettingsUnavailable()
	}
	return connect.NewResponse(&v1.GetRuntimeSettingsResponse{Settings: s.AsRuntimeSettings(s.Auth.Settings.Current())}), nil
}

func (s SettingsAPI) UpdateRuntimeSettings(ctx context.Context, req *connect.Request[v1.UpdateRuntimeSettingsRequest]) (*connect.Response[v1.UpdateRuntimeSettingsResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Auth.Settings == nil {
		return nil, runtimeSettingsUnavailable()
	}
	patch := req.Msg.GetPatch()
	if patch == nil {
		patch = &v1.RuntimeSettingsPatch{
			Account: req.Msg.GetAccount(),
			Agent:   req.Msg.GetAgent(),
			Storage: req.Msg.GetStorage(),
		}
	}
	var agentChanged bool
	value, err := s.Auth.Settings.Update(ctx, actor, req.Msg.Revision, func(next *runtimesettings.Values) error {
		previousAgent := next.Agent
		previousAdmission := next.Account.NostrAdmission
		if err := applyRuntimeSettings(next, patch); err != nil {
			return err
		}
		admission := next.Account.NostrAdmission
		if admission != previousAdmission && admission != runtimesettings.NostrAdmissionOff && !s.Auth.Config.NostrAuthZENConfigured() {
			return apperror.Wrap(runtimesettings.ErrInvalid, "settings_nostr_authzen_unconfigured", "Configure the Nostr AuthZEN gateway first", nil)
		}
		agentChanged = next.Agent != previousAgent
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, runtimesettings.ErrInvalid):
			return nil, endpoint.ConnectError(connect.CodeInvalidArgument, err)
		case errors.Is(err, runtimesettings.ErrConflict):
			return nil, endpoint.PublicConnectError(connect.CodeAborted, "runtime_settings_conflict", "Settings have changed. Reload them and try again")
		default:
			return nil, s.RPCError(ctx, err)
		}
	}
	s.Devices.SyncSSHSettings(s.Auth.Settings)
	if agentChanged && s.Agents != nil {
		s.Agents.NotifyLimitsChanged()
	}
	return connect.NewResponse(&v1.UpdateRuntimeSettingsResponse{Settings: s.AsRuntimeSettings(value)}), nil
}

func applyRuntimeSettings(next *runtimesettings.Values, patch *v1.RuntimeSettingsPatch) error {
	if patch.Account == nil && patch.Agent == nil && patch.Storage == nil && len(patch.LimitOverrides) == 0 {
		return apperror.Wrap(runtimesettings.ErrInvalid, "runtime_settings_empty_patch", "Select the settings to save", nil)
	}
	if value := patch.Account; value != nil {
		next.Account.Registration = value.Registration
		if value.SshEnabled != nil {
			next.Account.SSHEnabled = *value.SshEnabled
		}
		if value.NostrAdmission != nil {
			next.Account.NostrAdmission = runtimesettings.NostrAdmission(*value.NostrAdmission)
		}
	}
	if value := patch.Agent; value != nil {
		if int64(int(value.MaxConcurrentTurns)) != value.MaxConcurrentTurns ||
			int64(int(value.QuotaConcurrentTurns)) != value.QuotaConcurrentTurns {
			return apperror.Wrap(runtimesettings.ErrInvalid, "runtime_settings_concurrency_range", "The concurrency limit is outside the allowed range", nil)
		}
		next.Agent.MaxConcurrentTurns = int(value.MaxConcurrentTurns)
		next.Agent.QuotaConcurrentTurns = int(value.QuotaConcurrentTurns)
		if value.TickEnabled != nil {
			next.Agent.TickEnabled = *value.TickEnabled
		}
		if value.TickInterval != nil {
			duration, err := ParseRuntimeDuration(*value.TickInterval, "tick_interval")
			if err != nil {
				return err
			}
			next.Agent.TickInterval = duration
		}
	}
	if value := patch.Storage; value != nil {
		duration, err := ParseRuntimeDuration(value.TrashRetention, "trash_retention")
		if err != nil {
			return err
		}
		next.Storage = runtimesettings.Storage{
			MaxFileBytes: value.MaxFileBytes, TrashRetention: duration,
		}
	}
	return next.Overrides.Apply(patch.LimitOverrides)
}

func ParseRuntimeDuration(value, field string) (time.Duration, error) {
	duration, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || duration <= 0 {
		return 0, apperror.Wrap(runtimesettings.ErrInvalid, "duration_invalid", "Enter a positive duration with a unit", map[string]string{"field": field})
	}
	return duration, nil
}

func (s SettingsAPI) AsRuntimeSettings(value runtimesettings.Values) *v1.RuntimeSettings {
	base := value
	base.Overrides = runtimesettings.Limits{}
	result := &v1.RuntimeSettings{
		LimitOverrides: value.Overrides.Entries(), EffectiveLimits: processingLimits(value.Limits()), DefaultLimits: processingLimits(base.Limits()),
		Revision: value.Revision,
		Account: &v1.RuntimeAccountSettings{
			Registration:   value.Account.Registration,
			SshEnabled:     new(value.Account.SSHEnabled),
			NostrAdmission: v1.NostrAdmission(value.Account.NostrAdmission).Enum(),
		},
		Agent: &v1.RuntimeAgentSettings{
			MaxConcurrentTurns: int64(value.Agent.MaxConcurrentTurns), QuotaConcurrentTurns: int64(value.Agent.QuotaConcurrentTurns),
			TickEnabled: new(value.Agent.TickEnabled), TickInterval: new(value.Agent.TickInterval.String()),
		},
		Storage: &v1.RuntimeStorageSettings{
			MaxFileBytes:   value.Storage.MaxFileBytes,
			TrashRetention: value.Storage.TrashRetention.String(),
		},
		NostrAuthzenConfigured: s.Auth.Config.NostrAuthZENConfigured(),
	}
	// The editor needs to distinguish a fixed default from live inheritance,
	// even when both currently equal the HTTP timeout.
	result.DefaultLimits["upload_idle_timeout"] = int64(runtimesettings.UploadIdleDefault())
	return result
}
func runtimeSettingsUnavailable() error {
	return endpoint.PublicConnectError(connect.CodeUnavailable, "runtime_settings_unavailable", "Runtime settings are unavailable")
}

func processingLimits(l runtimesettings.Limits) map[string]int64 {
	result := l.Entries()
	result["zip_bytes"] = l.ZipBytes
	result["tree_entries"] = int64(l.TreeEntries)
	result["tree_bytes"] = int64(l.TreeBytes)
	return result
}
