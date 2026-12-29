// Package models pages a host model catalog and its reasoning levels.
package models

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"clara/pkg/tool"
)

type Level struct {
	Level       string `json:"level"`
	DisplayName string `json:"display_name,omitempty"`
}

type Option struct {
	Alias           string  `json:"alias"`
	DisplayName     string  `json:"display_name"`
	ReasoningLevels []Level `json:"reasoning_levels"`
}

type Page struct {
	Models       []Option `json:"models"`
	DefaultAlias string   `json:"default_alias"`
	NextCursor   string   `json:"next_cursor,omitempty"`
}

func List(load func(context.Context) ([]Option, string, error), invalid error) tool.Tool {
	return tool.Func(tool.Definition{
		Name: "clara__model__list", OutputSchema: tool.ResultSchema[Page](),
		Description: "List available models and reasoning levels for the current provider. Use alias as model and level as reasoning in tools.clara__subagent__spawn. Pass next_cursor as cursor for the next page.",
		Effects:     []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Limit  int    `json:"limit,omitempty" description:"Models per page. Defaults to 10 and caps at 30."`
		Cursor string `json:"cursor,omitempty" description:"The next_cursor from a previous page. Omit for the first page."`
	}) (tool.Result, error) {
		var after string
		if in.Cursor != "" {
			raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
			if err != nil || len(raw) == 0 || !utf8.Valid(raw) || base64.RawURLEncoding.EncodeToString(raw) != in.Cursor {
				return tool.Result{}, fmt.Errorf("%w: invalid model cursor", invalid)
			}
			after = string(raw)
		}
		models, fallback, err := load(ctx)
		if err != nil {
			return tool.Result{}, err
		}
		models = slices.Clone(models)
		slices.SortFunc(models, func(a, b Option) int { return strings.Compare(a.Alias, b.Alias) })
		limit := in.Limit
		if limit <= 0 {
			limit = 10
		}
		start := sort.Search(len(models), func(i int) bool { return models[i].Alias > after })
		end := start + min(limit, 30, len(models)-start)
		page := Page{Models: append([]Option{}, models[start:end]...), DefaultAlias: fallback}
		if end < len(models) {
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(models[end-1].Alias))
		}
		return tool.JSONResult(page)
	})
}
