package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"clara/internal/relay"
	"clara/pkg/tool"
)

type modelCatalogLevel struct {
	Level       string `json:"level"`
	DisplayName string `json:"display_name,omitempty"`
}

type modelCatalogOption struct {
	Alias           string              `json:"alias"`
	DisplayName     string              `json:"display_name"`
	ReasoningLevels []modelCatalogLevel `json:"reasoning_levels"`
}

type modelCatalogPage struct {
	Models       []modelCatalogOption `json:"models"`
	DefaultAlias string               `json:"default_alias"`
	NextCursor   string               `json:"next_cursor,omitempty"`
}

func (s *Service) listModelsTool(account string) tool.Tool {
	return tool.Func(tool.Definition{
		Name:        "list_models",
		Description: "List the models and reasoning levels available to this account. Use the returned alias and level values with manage_conversations. Pass next_cursor as cursor to read the next page.",
		Effects:     []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Limit  int    `json:"limit,omitempty" jsonschema:"Models per page. Defaults to 10 and caps at 30."`
		Cursor string `json:"cursor,omitempty" jsonschema:"The next_cursor from a previous page. Omit for the first page."`
	}) (tool.Result, error) {
		var after string
		if in.Cursor != "" {
			raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
			if err != nil || len(raw) == 0 || !utf8.Valid(raw) || base64.RawURLEncoding.EncodeToString(raw) != in.Cursor {
				return tool.Result{}, fmt.Errorf("%w: invalid model cursor", ErrInvalid)
			}
			after = string(raw)
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 10
		}
		limit = min(limit, 30)
		if s.ListModels == nil {
			return tool.Result{}, errors.New("model catalog is unavailable")
		}
		models, fallback, err := s.ListModels(ctx, account)
		if err != nil {
			return tool.Result{}, err
		}
		models = slices.Clone(models)
		slices.SortFunc(models, func(a, b relay.Model) int { return strings.Compare(a.ID, b.ID) })
		start := sort.Search(len(models), func(i int) bool { return models[i].ID > after })
		end := min(start+limit, len(models))
		page := modelCatalogPage{Models: make([]modelCatalogOption, 0, end-start), DefaultAlias: fallback}
		for _, entry := range models[start:end] {
			levels := entry.Levels()
			option := modelCatalogOption{Alias: entry.ID, DisplayName: entry.DisplayName, ReasoningLevels: make([]modelCatalogLevel, 0, len(levels))}
			for _, level := range levels {
				option.ReasoningLevels = append(option.ReasoningLevels, modelCatalogLevel(level))
			}
			page.Models = append(page.Models, option)
		}
		if end < len(models) {
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(models[end-1].ID))
		}
		return resultJSON(page)
	})
}
