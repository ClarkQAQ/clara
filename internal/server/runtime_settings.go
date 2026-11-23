package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara-cloud/internal/billing"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/runtimesettings"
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
		if err := applyRuntimeSettings(next, patch); err != nil {
			return err
		}
		agentChanged = next.Agent != previousAgent
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, runtimesettings.ErrInvalid):
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		case errors.Is(err, runtimesettings.ErrConflict):
			return nil, connect.NewError(connect.CodeAborted, errors.New("设置已被更新，请重新加载"))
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
	if patch.Account == nil && patch.Agent == nil && patch.Storage == nil && patch.Speech == nil && patch.Billing == nil {
		return fmt.Errorf("%w：请选择要保存的设置", runtimesettings.ErrInvalid)
	}
	if value := patch.Account; value != nil {
		duration, err := parseRuntimeDuration(value.SessionTtl, "登录有效期")
		if err != nil {
			return err
		}
		next.Account = runtimesettings.Account{Registration: value.Registration, SessionTTL: duration}
	}
	if value := patch.Agent; value != nil {
		if int64(int(value.MaxConcurrentTurns)) != value.MaxConcurrentTurns ||
			int64(int(value.QuotaConcurrentTurns)) != value.QuotaConcurrentTurns {
			return fmt.Errorf("%w：并发上限超出允许范围", runtimesettings.ErrInvalid)
		}
		next.Agent = runtimesettings.Agent{
			MaxConcurrentTurns: int(value.MaxConcurrentTurns), QuotaConcurrentTurns: int(value.QuotaConcurrentTurns),
			QuotaTokensPerMonth: value.QuotaTokensPerMonth,
		}
	}
	if value := patch.Storage; value != nil {
		duration, err := parseRuntimeDuration(value.TrashRetention, "回收站保留期")
		if err != nil {
			return err
		}
		next.Storage = runtimesettings.Storage{
			MaxFileBytes: value.MaxFileBytes, QuotaStorageBytes: value.QuotaStorageBytes, TrashRetention: duration,
		}
	}
	if value := patch.Speech; value != nil {
		duration, err := parseRuntimeDuration(value.RequestTimeout, "语音生成超时")
		if err != nil {
			return err
		}
		if int64(int(value.Seed)) != value.Seed {
			return fmt.Errorf("%w：采样种子超出允许范围", runtimesettings.ErrInvalid)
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
	if value := patch.Billing; value != nil {
		tiers := make([]billing.Tier, 0, len(value.Tiers))
		for _, input := range value.Tiers {
			duration, err := parseRuntimeDuration(input.GetDefaultDuration(), "订阅有效时长")
			if err != nil {
				return err
			}
			tier := billing.Tier{ID: input.GetId(), Name: input.GetName(), DefaultDuration: duration, Unlimited: input.GetUnlimited()}
			for _, window := range input.GetWindows() {
				period, err := parseRuntimeDuration(window.GetPeriod(), "额度重置周期")
				if err != nil {
					return err
				}
				tier.Windows = append(tier.Windows, billing.QuotaWindow{ID: window.GetId(), Name: window.GetName(), Period: period, Amount: window.GetAmount()})
			}
			tiers = append(tiers, tier)
		}
		next.Billing = billing.Settings{Tiers: tiers}
	}
	return nil
}

func parseRuntimeDuration(value, label string) (time.Duration, error) {
	duration, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%w：%s需填写带单位的正数时长", runtimesettings.ErrInvalid, label)
	}
	return duration, nil
}

func (s *Server) asRuntimeSettings(value runtimesettings.Values) *v1.RuntimeSettings {
	result := &v1.RuntimeSettings{
		Revision: value.Revision,
		Account:  &v1.RuntimeAccountSettings{Registration: value.Account.Registration, SessionTtl: value.Account.SessionTTL.String()},
		Agent: &v1.RuntimeAgentSettings{
			MaxConcurrentTurns: int64(value.Agent.MaxConcurrentTurns), QuotaConcurrentTurns: int64(value.Agent.QuotaConcurrentTurns),
			QuotaTokensPerMonth: value.Agent.QuotaTokensPerMonth,
		},
		Storage: &v1.RuntimeStorageSettings{
			MaxFileBytes: value.Storage.MaxFileBytes, QuotaStorageBytes: value.Storage.QuotaStorageBytes,
			TrashRetention: value.Storage.TrashRetention.String(),
		},
		Speech: &v1.RuntimeSpeechSettings{
			DefaultVoice: value.Speech.DefaultVoice, Instruction: value.Speech.Instruction, CfgScale: value.Speech.CFGScale,
			Seed: int64(value.Speech.Seed), RequestTimeout: value.Speech.RequestTimeout.String(), MaxAudioBytes: value.Speech.MaxAudioBytes,
		},
		SpeechConfigured: strings.TrimSpace(s.Auth.Config.SpeechHTTPURL) != "",
		Billing:          &v1.RuntimeBillingSettings{Currency: s.billingService().Currency},
	}
	for _, voice := range value.Speech.Voices {
		result.Speech.Voices = append(result.Speech.Voices, &v1.RuntimeSpeechVoice{Alias: voice.Alias, Id: voice.ID})
	}
	for _, tier := range value.Billing.Tiers {
		wire := &v1.SubscriptionTier{Id: tier.ID, Name: tier.Name, DefaultDuration: tier.DefaultDuration.String(), Unlimited: tier.Unlimited}
		for _, window := range tier.Windows {
			wire.Windows = append(wire.Windows, &v1.SubscriptionQuotaWindow{
				Id: window.ID, Name: window.Name, Period: window.Period.String(), Amount: window.Amount,
			})
		}
		result.Billing.Tiers = append(result.Billing.Tiers, wire)
	}
	return result
}

func runtimeSettingsUnavailable() error {
	return connect.NewError(connect.CodeUnavailable, errors.New("运行设置不可用"))
}
