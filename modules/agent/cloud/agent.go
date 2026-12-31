// Package agent provides Cloud execution, tools and background workers.
package agent

import (
	"log/slog"
	"maps"
	"slices"

	contexttools "clara/internal/selected/agent/agent/context"
	projecttools "clara/internal/selected/agent/agent/project"
	runtimetools "clara/internal/selected/agent/agent/runtime"
	sessiontools "clara/internal/selected/agent/agent/session"
	childtools "clara/internal/selected/agent/agent/subagent"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/agent/cloud/execution"
	"clara/internal/selected/agent/cloud/inspection"
	"clara/internal/selected/agent/cloud/recovery"
	heartbeat "clara/internal/selected/agent/cloud/tick"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/agent/cloud/workers"
	automationtools "clara/internal/selected/automation/agent"
	"clara/internal/selected/chat/cloud/extension"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/services"
	"clara/internal/selected/devices/cloud"
	imagetools "clara/internal/selected/media/agent/image"
	modeltools "clara/internal/selected/models/agent"
	librarytools "clara/internal/selected/storage/agent"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"github.com/samber/do/v2"
)

type Service struct {
	*services.Services `do:""`
	AutomationTools    *automationtools.Service `do:""`
	ContextTools       *contexttools.Service    `do:""`
	Execution          *execution.Service       `do:""`
	ImageTools         *imagetools.Service      `do:""`
	Images             *viewtools.Service       `do:""`
	Inspection         *inspection.Service      `do:""`
	ModelTools         *modeltools.Service      `do:""`
	Prompting          *prompting.Service       `do:""`
	SessionTools       *sessiontools.Service    `do:""`
	Subagents          *childtools.Service      `do:""`
	Ticks              *heartbeat.Service       `do:""`
	Tools              *toolset.Service         `do:""`
	Workers            *workers.Service         `do:""`
}

// New assembles a Cloud host. Bind providers and delivery callbacks before starting workers.
func New(database *store.Store, blobs *blob.Store, devices *device.Service, language model.LanguageModel, limit int, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	i := do.New(Register)
	do.ProvideValue(i, database)
	do.ProvideValue(i, &host.Storage{Blobs: blobs, Devices: devices})
	do.ProvideValue(i, &host.Policy{MaxTurns: limit})
	do.ProvideValue(i, new(host.Channels))
	do.ProvideValue(i, new(host.AutomationKeys))
	do.ProvideValue(i, new(host.ImageKeys))
	do.ProvideValue(i, logger)
	s := do.MustInvoke[*Service](i)
	s.Model = language
	return s
}

// Register installs the Agent services in the Cloud process or a standalone host.
// The caller provides persistence inputs, policy, storage and channel resources.
func Register(i do.Injector) {
	services.Register(i)
	registerRuntime(i)
}

func Enable(i do.Injector, useDemo bool) error {
	registerRuntime(i)
	s, err := do.Invoke[*Service](i)
	if err != nil {
		return err
	}
	if useDemo {
		s.Model = demo.Fixture{}
	}
	return nil
}

func registerRuntime(i do.Injector) {
	do.Provide(i, func(i do.Injector) (extension.Tools, error) {
		db := do.MustInvoke[*store.Store](i)
		var groups extension.Tools
		for _, key := range slices.Sorted(maps.Keys(toolProviders)) {
			groups = append(groups, toolProviders[key](db))
		}
		for _, key := range slices.Sorted(maps.Keys(storageToolProviders)) {
			groups = append(groups, storageToolProviders[key](db, do.MustInvoke[*host.Storage](i).Blobs))
		}
		return groups, nil
	})
	do.Provide(i, do.InvokeStruct[*automationtools.Service])
	do.Provide(i, do.InvokeStruct[*childtools.Service])
	do.Provide(i, do.InvokeStruct[*contexttools.Service])
	do.Provide(i, do.InvokeStruct[*execution.Service])
	do.Provide(i, do.InvokeStruct[*heartbeat.Service])
	do.Provide(i, do.InvokeStruct[*inspection.Service])
	do.Provide(i, do.InvokeStruct[*librarytools.Service])
	do.Provide(i, do.InvokeStruct[*modeltools.Service])
	do.Provide(i, do.InvokeStruct[*projecttools.Service])
	do.Provide(i, do.InvokeStruct[*prompting.Service])
	do.Provide(i, do.InvokeStruct[*recovery.Service])
	do.Provide(i, do.InvokeStruct[*runtimetools.Service])
	do.Provide(i, do.InvokeStruct[*sessiontools.Service])
	do.Provide(i, do.InvokeStruct[*toolset.Service])
	do.Provide(i, do.InvokeStruct[*viewtools.Service])
	do.Provide(i, do.InvokeStruct[*workers.Service])

	do.Provide(i, func(i do.Injector) (*Service, error) {
		s, err := do.InvokeStruct[*Service](i)
		if err != nil {
			return nil, err
		}
		// Execution depends on the scheduler through conversations.
		s.Services.Workers, s.Services.Ticks, s.Services.Inspection = s.Workers, s.Ticks, s.Inspection
		s.Scheduler.FinishStoppedTurn = s.Execution.FinishStoppedTurn
		return s, nil
	})
}

type toolFactory = extension.Factory
type storageToolFactory func(*store.Store, *blob.Store) extension.Group
