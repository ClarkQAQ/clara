package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/runtimesettings"
	"connectrpc.com/connect"
)

func (s *Server) GetRuntimeSettings(ctx context.Context, req *connect.Request[v1.GetRuntimeSettingsRequest]) (*connect.Response[v1.GetRuntimeSettingsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	if s.Auth.Settings == nil {
		return nil, runtimeSettingsUnavailable()
	}
	return connect.NewResponse(&v1.GetRuntimeSettingsResponse{Settings: s.asRuntimeSettings(s.Auth.Settings.Current())}), nil
}

func (s *Server) UpdateRuntimeSettings(ctx context.Context, req *connect.Request[v1.UpdateRuntimeSettingsRequest]) (*connect.Response[v1.UpdateRuntimeSettingsResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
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
			Speech:  req.Msg.GetSpeech(),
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
			return nil, connectError(connect.CodeInvalidArgument, err)
		case errors.Is(err, runtimesettings.ErrConflict):
			return nil, publicConnectError(connect.CodeAborted, "runtime_settings_conflict", "Settings have changed. Reload them and try again")
		default:
			return nil, s.rpcError(ctx, err)
		}
	}
	if agentChanged && s.Agents != nil {
		s.Agents.NotifyLimitsChanged()
	}
	return connect.NewResponse(&v1.UpdateRuntimeSettingsResponse{Settings: s.asRuntimeSettings(value)}), nil
}

func applyRuntimeSettings(next *runtimesettings.Values, patch *v1.RuntimeSettingsPatch) error {
	if patch.Account == nil && patch.Agent == nil && patch.Storage == nil && patch.Speech == nil {
		return apperror.Wrap(runtimesettings.ErrInvalid, "runtime_settings_empty_patch", "Select the settings to save", nil)
	}
	if value := patch.Account; value != nil {
		duration, err := parseRuntimeDuration(value.SessionTtl, "session_ttl")
		if err != nil {
			return err
		}
		next.Account.Registration = value.Registration
		next.Account.SessionTTL = duration
		if value.NostrAdmission != nil {
			next.Account.NostrAdmission = runtimesettings.NostrAdmission(*value.NostrAdmission)
		}
	}
	if value := patch.Agent; value != nil {
		if int64(int(value.MaxConcurrentTurns)) != value.MaxConcurrentTurns ||
			int64(int(value.QuotaConcurrentTurns)) != value.QuotaConcurrentTurns {
			return apperror.Wrap(runtimesettings.ErrInvalid, "runtime_settings_concurrency_range", "The concurrency limit is outside the allowed range", nil)
		}
		next.Agent = runtimesettings.Agent{
			MaxConcurrentTurns: int(value.MaxConcurrentTurns), QuotaConcurrentTurns: int(value.QuotaConcurrentTurns),
		}
	}
	if value := patch.Storage; value != nil {
		duration, err := parseRuntimeDuration(value.TrashRetention, "trash_retention")
		if err != nil {
			return err
		}
		next.Storage = runtimesettings.Storage{
			MaxFileBytes: value.MaxFileBytes, TrashRetention: duration,
		}
	}
	if value := patch.Speech; value != nil {
		duration, err := parseRuntimeDuration(value.RequestTimeout, "speech_timeout")
		if err != nil {
			return err
		}
		if int64(int(value.Seed)) != value.Seed {
			return apperror.Wrap(runtimesettings.ErrInvalid, "runtime_settings_seed_range", "The sampling seed is outside the allowed range", nil)
		}
		voices := make([]runtimesettings.Voice, 0, len(value.Voices))
		for _, voice := range value.Voices {
			voices = append(voices, runtimesettings.Voice{Alias: voice.GetAlias(), ID: voice.GetId()})
		}
		next.Speech = runtimesettings.Speech{
			Voices: voices, DefaultVoice: value.DefaultVoice, Instruction: value.Instruction,
			CFGScale: value.CfgScale, Seed: int(value.Seed), RequestTimeout: duration, MaxAudioBytes: value.MaxAudioBytes,
		}
	}
	return nil
}

func parseRuntimeDuration(value, field string) (time.Duration, error) {
	duration, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || duration <= 0 {
		return 0, apperror.Wrap(runtimesettings.ErrInvalid, "duration_invalid", "Enter a positive duration with a unit", map[string]string{"field": field})
	}
	return duration, nil
}

func (s *Server) asRuntimeSettings(value runtimesettings.Values) *v1.RuntimeSettings {
	result := &v1.RuntimeSettings{
		Revision: value.Revision,
		Account: &v1.RuntimeAccountSettings{
			Registration: value.Account.Registration, SessionTtl: value.Account.SessionTTL.String(),
			NostrAdmission: v1.NostrAdmission(value.Account.NostrAdmission).Enum(),
		},
		Agent: &v1.RuntimeAgentSettings{
			MaxConcurrentTurns: int64(value.Agent.MaxConcurrentTurns), QuotaConcurrentTurns: int64(value.Agent.QuotaConcurrentTurns),
		},
		Storage: &v1.RuntimeStorageSettings{
			MaxFileBytes:   value.Storage.MaxFileBytes,
			TrashRetention: value.Storage.TrashRetention.String(),
		},
		Speech: &v1.RuntimeSpeechSettings{
			DefaultVoice: value.Speech.DefaultVoice, Instruction: value.Speech.Instruction, CfgScale: value.Speech.CFGScale,
			Seed: int64(value.Speech.Seed), RequestTimeout: value.Speech.RequestTimeout.String(), MaxAudioBytes: value.Speech.MaxAudioBytes,
		},
		SpeechConfigured:       strings.TrimSpace(s.Auth.Config.SpeechHTTPURL) != "",
		NostrAuthzenConfigured: s.Auth.Config.NostrAuthZENConfigured(),
	}
	for _, voice := range value.Speech.Voices {
		result.Speech.Voices = append(result.Speech.Voices, &v1.RuntimeSpeechVoice{Alias: voice.Alias, Id: voice.ID})
	}
	return result
}

func runtimeSettingsUnavailable() error {
	return publicConnectError(connect.CodeUnavailable, "runtime_settings_unavailable", "Runtime settings are unavailable")
}
