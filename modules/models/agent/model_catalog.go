package model

import (
	"context"
	"errors"
	"fmt"

	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	modelstool "clara/pkg/tool/models"
	"clara/pkg/tool/subagent"
)

func (s *Service) List(account string) tool.Tool {
	return modelstool.List(func(ctx context.Context) ([]modelstool.Option, string, error) {
		if s.ListModels == nil {
			return nil, "", errors.New("model catalog is unavailable")
		}
		models, fallback, err := s.ListModels(ctx, account)
		if err != nil {
			return nil, "", err
		}
		options := make([]modelstool.Option, 0, len(models))
		for _, entry := range models {
			levels := entry.Levels()
			option := modelstool.Option{Alias: entry.ID, DisplayName: entry.DisplayName, ReasoningLevels: make([]modelstool.Level, 0, len(levels))}
			for _, level := range levels {
				option.ReasoningLevels = append(option.ReasoningLevels, modelstool.Level(level))
			}
			options = append(options, option)
		}
		return options, fallback, nil
	}, host.ErrInvalid)
}

func (s *Service) SelectTaskModel(ctx context.Context, j turnstate.Job, parent model.LanguageModel, spec subagent.Spec) (model.LanguageModel, string, error) {
	if (spec.Model == "" || spec.Model == parent.Model() && s.SelectModel == nil) && spec.Reasoning == "" {
		return parent, j.Effort, nil
	}
	if s.SelectModel == nil {
		return nil, "", errors.New("subagent model selection is unavailable")
	}
	alias := spec.Model
	if alias == "" {
		alias = parent.Model()
	}
	alias, err := s.SelectModel(ctx, nil, j.Account, alias, spec.Reasoning)
	if errors.Is(err, relay.ErrModel) {
		return nil, "", fmt.Errorf("%w. Check the model alias and reasoning level with clara__model__list", err)
	}
	if err != nil {
		return nil, "", err
	}
	// An explicit choice uses current capabilities even if the alias is unchanged.
	language, err := s.LanguageModel(ctx, j.Account, alias, spec.Reasoning)
	if err != nil {
		return nil, "", err
	}
	if language == nil || language.Model() != alias {
		return nil, "", relay.ErrModel
	}
	return language, spec.Reasoning, nil
}
