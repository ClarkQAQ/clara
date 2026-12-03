package agent

import (
	"context"
	"errors"

	"clara/internal/db/ent"
	"clara/pkg/tool"
)

func (s *Service) tickSubscriptionsTool(account string) tool.Tool {
	type input struct {
		Action string `json:"action" enum:"list,put,delete" description:"List followed topics and URLs, save a follow, or remove a follow."`
		ID     string `json:"id,omitempty" description:"Follow ID for editing or removing it."`
		Target string `json:"target,omitempty" description:"Topic or absolute HTTP(S) URL to follow."`
	}
	return tool.Func(tool.Definition{
		Name: "manage_tick_subscriptions", Effects: []tool.Effect{tool.EffectWrite},
		Description: "List and manage topics or links the user follows during your background heartbeat. Add, edit, or remove a follow only when the user explicitly asks. Saving a changed follow schedules a heartbeat.",
	}, func(ctx context.Context, in input) (tool.Result, error) {
		switch in.Action {
		case "list":
			values, err := s.ListTickSubscriptions(ctx, account)
			if err != nil {
				return tool.Result{}, err
			}
			return resultJSON(values)
		case "put":
			value, err := s.PutTickSubscription(ctx, account, TickSubscription{ID: in.ID, Target: in.Target})
			if err == nil {
				return resultJSON(value)
			}
			if errors.Is(err, ErrInvalid) || ent.IsNotFound(err) {
				return tool.ErrorResult("The topic, URL, or follow ID is invalid."), nil
			}
			return tool.Result{}, err
		case "delete":
			if err := s.DeleteTickSubscription(ctx, account, in.ID); err != nil {
				if errors.Is(err, ErrInvalid) || ent.IsNotFound(err) {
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
