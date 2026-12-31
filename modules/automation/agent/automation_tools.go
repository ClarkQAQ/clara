package automation

import (
	"context"
	"strings"

	automations "clara/internal/selected/automation/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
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
		setIfPresent(&rule.Title, in.Title)
		setIfPresent(&rule.Prompt, in.Prompt)
		setIfPresent(&rule.Expression, in.Expression)
		setIfPresent(&rule.Enabled, in.Enabled)
		setIfPresent(&rule.IMAPHost, in.IMAPHost)
		setIfPresent(&rule.IMAPPort, in.IMAPPort)
		setIfPresent(&rule.IMAPMailbox, in.IMAPMailbox)
		setIfPresent(&rule.IMAPUsername, in.IMAPUsername)
		saved, _, err := s.Automation.PutWithCredentials(ctx, j.Account, rule, in.IMAPPassword)
		return saved, err
	})
}

func setIfPresent[T any](field *T, value *T) {
	if value != nil {
		*field = *value
	}
}
