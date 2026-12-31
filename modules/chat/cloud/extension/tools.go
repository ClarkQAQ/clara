// Package extension defines optional tools for Cloud conversations.
package extension

import (
	"context"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type Factory func(*store.Store) Group
type Group struct {
	Read           func(string) []tool.Tool
	Write          func(turn.Job) []tool.Tool
	Policy         func(map[string]bool, bool) (string, string, error)
	Writes         func(string) bool
	RecoverScript  func(context.Context, turn.Job, model.ToolCall) (any, error)
	RecoverEffects func(context.Context, *ent.Client, turn.Job, *checkpoint.State) error
}

type Tools []Group

func (groups Tools) Read(account string) []tool.Tool {
	var tools []tool.Tool
	for _, g := range groups {
		if g.Read != nil {
			tools = append(tools, g.Read(account)...)
		}
	}
	return tools
}
func (groups Tools) Write(j turn.Job) []tool.Tool {
	var tools []tool.Tool
	for _, g := range groups {
		if g.Write != nil {
			tools = append(tools, g.Write(j)...)
		}
	}
	return tools
}
func (groups Tools) RecoverEffects(ctx context.Context, c *ent.Client, j turn.Job, state *checkpoint.State) error {
	for _, g := range groups {
		if g.RecoverEffects != nil {
			if err := g.RecoverEffects(ctx, c, j, state); err != nil {
				return err
			}
		}
	}
	return nil
}
