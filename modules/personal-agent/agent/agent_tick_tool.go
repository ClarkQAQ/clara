package tick

import (
	"context"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/subscriptions"
	"clara/pkg/tool"
)

func (s *Service) TickSubscriptionsTool(account string) tool.Tool {
	type input struct {
		Action string `json:"action" enum:"list,put,delete" description:"List followed topics and URLs, save a follow, or remove a follow."`
		ID     string `json:"id,omitempty" description:"Required for delete. Set on put to edit an existing follow."`
		Target string `json:"target,omitempty" description:"Required for put. Topic or absolute HTTP(S) URL."`
	}
	description := "List and manage followed topics or links. Add, edit, or remove a follow only when the user explicitly asks."
	if s.Limits().TickEnabled {
		description += " Saving a new or changed follow requests a heartbeat."
	} else {
		description += " Background heartbeats are disabled. New and changed follows stay pending until heartbeats resume."
	}
	return tool.Func(tool.Definition{
		Name: "clara__tick__manage_subscriptions", OutputSchema: tool.UnionSchema(tool.ResultSchema[[]subscriptions.TickSubscription](), tool.ResultSchema[subscriptions.TickSubscription](), tool.TextSchema()), Effects: []tool.Effect{tool.EffectWrite},
		Description: description,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		switch in.Action {
		case "list":
			values, err := s.Subscriptions.ListSubscriptions(ctx, account)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.JSONResult(values)
		case "put":
			if strings.TrimSpace(in.Target) == "" {
				return tool.ErrorResult("put requires target (a topic or HTTP(S) URL)."), nil
			}
			value, err := s.Subscriptions.PutSubscription(ctx, account, subscriptions.TickSubscription{ID: in.ID, Target: in.Target})
			if err == nil {
				return tool.JSONResult(value)
			}
			if errors.Is(err, host.ErrInvalid) || ent.IsNotFound(err) {
				return tool.ErrorResult("The topic, URL, or follow ID is invalid."), nil
			}
			return tool.Result{}, err
		case "delete":
			if in.ID == "" {
				return tool.ErrorResult("delete requires id from list."), nil
			}
			if err := s.Subscriptions.DeleteSubscription(ctx, account, in.ID); err != nil {
				if errors.Is(err, host.ErrInvalid) || ent.IsNotFound(err) {
					return tool.ErrorResult("The follow ID is invalid."), nil
				}
				return tool.Result{}, err
			}
			return tool.TextResult("Follow removed."), nil
		default:
			return tool.ErrorResult("Choose list, put, or delete."), nil
		}
	})
}
