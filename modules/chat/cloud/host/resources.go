package host

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

type Persistence struct {
	DB  *store.Store `do:""`
	Log *slog.Logger `do:""`
}

type Policy struct {
	Settings             *runtimesettings.Store
	QuotaConcurrentTurns int
	MaxTurns             int
}

type Models struct {
	ResolveModel func(context.Context, string, string, string) (model.LanguageModel, error)
	SelectModel  func(context.Context, *ent.Tx, string, string, string) (string, error)
	ListModels   func(context.Context, string) ([]relay.Model, string, error)
	Model        model.LanguageModel
}

type Delivery struct {
	ChannelTyping        func(context.Context, string, string)
	AwaitChannelDelivery func(context.Context, string, string, string) string
}

type Channels struct {
	ToolChannels *toolchannel.Service `do:""`
}

type AutomationKeys struct {
	AutomationSecrets *secret.Box `do:""`
}

type ImageKeys struct {
	ImageReferenceSecrets *secret.Box `do:""`
}

type Storage struct {
	Blobs     *blob.Store        `do:""`
	Knowledge *knowledge.Service `do:""`
	Devices   *device.Service    `do:""`
}

type Signals struct {
	Wake, TitleWake, TickWake, PersonalWake chan struct{}
	Background                              sync.WaitGroup
}

var (
	ErrContextChanged = apperror.New("context_changed", "Context changed. Refresh to view it.")
	ErrPersonalAgent  = apperror.New("personal_agent_unavailable", "The current plan does not include the personal Agent")
	ErrConfirmation   = apperror.New("operation_confirmation_required", "Review the interrupted operation and confirm before continuing")
	ErrInvalid        = errors.New("invalid request")
	ErrArchived       = errors.New("conversation is archived")
	ErrLocked         = apperror.New("conversation_locked", "Unlock this chat first")
	ErrBusy           = errors.New("conversation has an active turn")
	ErrNotOrdinary    = errors.New("operation requires an ordinary conversation")
	ErrStalePlan      = apperror.New("plan_stale", "This plan is stale. Approve the latest plan in this chat.")
)

func (s *Policy) Limits() runtimesettings.Agent {
	if s.Settings != nil {
		return s.Settings.Agent()
	}
	limits := runtimesettings.Defaults().Agent
	limits.MaxConcurrentTurns = s.MaxTurns
	limits.QuotaConcurrentTurns = s.QuotaConcurrentTurns
	return limits
}

func (s *Signals) NotifyLimitsChanged() {
	s.Signal()
	s.SignalTick()
}

func (s *Signals) Signal() {
	select {
	case s.PersonalWake <- struct{}{}:
	default:
	}
	select {
	case s.Wake <- struct{}{}:
	default:
	}
	select {
	case s.TitleWake <- struct{}{}:
	default:
	}
}

func Now() int64 { return time.Now().UnixMilli() }

func Flag(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func (s *Models) LanguageModel(ctx context.Context, account, alias, effort string) (model.LanguageModel, error) {
	if s.ResolveModel != nil {
		return s.ResolveModel(ctx, account, alias, effort)
	}
	return s.Model, nil
}

func ModelPrompts(language model.LanguageModel) (allRequests, agent string) {
	if m, ok := language.(interface{ ModelPrompts() (string, string) }); ok {
		return m.ModelPrompts()
	}
	return "", ""
}
