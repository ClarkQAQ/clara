package automation

import (
	"context"
	"strings"

	automations "clara/internal/agent/automation"
	turnstate "clara/internal/agent/turn"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

func (s *Service) Tools(j turnstate.Job) []tool.Tool {
	return Tools(func(ctx context.Context, op string, in Input, call string) (any, error) {
		if err := automations.RequireAutomationAccount(ctx, s.DB.Client, j.Account); err != nil {
			return nil, err
		}
		switch op {
		case "list":
			rules, err := s.Automation.List(ctx, j.Account)
			if err != nil {
				return nil, err
			}
			out := List{Rules: []Entry{}}
			query := strings.ToLower(strings.TrimSpace(in.Query))
			for _, a := range rules {
				if query == "" || strings.Contains(strings.ToLower(a.Title+"\n"+a.Kind+"\n"+a.Prompt), query) {
					out.Rules = append(out.Rules, Entry{ID: a.ID, Kind: a.Kind, Title: a.Title, Next: a.Next, Enabled: a.Enabled})
				}
			}
			return out, nil
		case "run":
			if call == "" {
				call = id.New("call")
			}
			request := id.Derive("trigger", "automation.tool", j.Turn+"\x00"+call)
			key, err := s.Automation.RunNow(ctx, j.Account, in.ID, request)
			return Triggered{RunID: key}, err
		case "runs":
			rows, next, err := s.Automation.Runs(ctx, j.Account, in.ID, in.Before)
			if rows == nil {
				rows = []automations.AutomationRunSummary{}
			}
			return History{Runs: rows, NextBefore: next}, err
		case "remove":
			return Removed{ID: in.ID}, s.Automation.Delete(ctx, j.Account, in.ID)
		}
		rule := automations.Automation{Kind: in.Kind, Enabled: true}
		if op != "make" {
			row, err := automations.OwnedAutomation(ctx, s.DB.Client, j.Account, in.ID)
			if err != nil {
				return nil, err
			}
			rule = automations.AutomationFromRow(row)
			if op == "config" {
				return rule, nil
			}
		}
		if in.Title != nil {
			rule.Title = *in.Title
		}
		if in.Prompt != nil {
			rule.Prompt = *in.Prompt
		}
		if in.Expression != nil {
			rule.Expression = *in.Expression
		}
		if in.Enabled != nil {
			rule.Enabled = *in.Enabled
		}
		if in.IMAPHost != nil {
			rule.IMAPHost = *in.IMAPHost
		}
		if in.IMAPPort != nil {
			rule.IMAPPort = *in.IMAPPort
		}
		if in.IMAPMailbox != nil {
			rule.IMAPMailbox = *in.IMAPMailbox
		}
		if in.IMAPUsername != nil {
			rule.IMAPUsername = *in.IMAPUsername
		}
		saved, _, err := s.Automation.PutWithCredentials(ctx, j.Account, rule, in.IMAPPassword)
		return saved, err
	})
}
