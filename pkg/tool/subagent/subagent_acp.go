package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	acpsdk "github.com/coder/acp-go-sdk"
)

// ToolsWithACP shares a single name space between local and external tasks.
func ToolsWithACP(scope *Scope, acp *ACPBackend, router Backend) []tool.Tool {
	items := Tools(scope, true)
	for i, t := range items {
		switch t.Info().Name {
		case subagentPrefix + "wait":
			items[i] = WaitAgent(router)
		case subagentPrefix + "close":
			items[i] = CloseAgent(router)
		default:
			items[i] = &routedSubagent{t, acp, router, scope}
		}
	}
	return items
}

type routedSubagent struct {
	tool.Tool
	external *ACPBackend
	router   Backend
	scope    *Scope
}

func (r *routedSubagent) Info() model.ToolInfo {
	info := r.Tool.Info()
	if info.Name == subagentPrefix+"list" {
		info.Description += " Pass role and optional cursor to list resumable sessions from an external ACP agent."
		info.OutputSchema = tool.UnionSchema(info.OutputSchema, tool.ResultSchema[acpsdk.ListSessionsResponse]())
	}
	return info
}
func (r *routedSubagent) Run(ctx context.Context, c model.ToolCall) (tool.Result, error) {
	var sel struct {
		Name, To, Role string
		Cursor         *string
	}
	if err := json.Unmarshal([]byte(c.Input), &sel); err != nil {
		return r.Tool.Run(ctx, c)
	}
	op := strings.TrimPrefix(r.Tool.Info().Name, subagentPrefix)
	item := r.Tool
	if wrapped, ok := item.(subagentCall); ok {
		item = wrapped.Tool
	}
	if invalid, ok := tool.ValidateInput(item, c.Input); !ok {
		return invalid, nil
	}
	if op == "list" && sel.Role != "" {
		return taskResult(r.external.listSessions(ctx, sel.Role, sel.Cursor))
	}
	if op == "list" {
		var in subagentList
		if err := json.Unmarshal([]byte(c.Input), &in); err != nil {
			return tool.Result{}, err
		}
		infos, err := r.router.List(ctx)
		if err != nil {
			return tool.Result{}, err
		}
		rows := []subagentRow{}
		for _, info := range infos {
			if in.Archived || !info.Archived {
				rows = append(rows, info.row(true))
			}
		}
		return subagentResult(map[string]any{"agents": rows, "tools": subagentOffers(r.scope.availableCapabilities())})
	}
	if op == "spawn" {
		if _, ok := r.external.Agents[sel.Role]; !ok {
			if r.external.lookup(sel.Name) != nil {
				return tool.Result{}, errors.New("subagent name is already in use")
			}
			return r.Tool.Run(ctx, c)
		}
		var in subagentSpawn
		if err := json.Unmarshal([]byte(c.Input), &in); err != nil {
			return tool.Result{}, err
		}
		if in.Model != nil || in.Reasoning != "" || in.Schema != nil || in.Context == "fork" || in.Location != nil || in.Tools != nil {
			return tool.Result{}, errors.New("external roles use the configured ACP model, context, directory and tools")
		}
		info, err := r.router.Spawn(ctx, Spec{Name: in.Name, Role: in.Role, Message: in.Task, ResumeSessionID: in.ResumeSessionID, Sources: in.Sources, Acceptance: in.Acceptance, script: &subagentSpec{once: in.Once}})
		if err != nil {
			return tool.Result{}, err
		}
		if in.Once || in.Wait {
			return r.wait(ctx, info.ID)
		}
		return subagentResult(map[string]any{"name": info.Name, "conversation": info.ID, "tools": []string{}})
	}
	target := sel.Name
	if op == "send" {
		target = sel.To
	}
	e := r.external.lookup(target)
	if e == nil {
		return r.Tool.Run(ctx, c)
	}
	r.external.mu.Lock()
	info := e.info
	r.external.mu.Unlock()
	switch op {
	case "send":
		var in subagentSend
		if err := json.Unmarshal([]byte(c.Input), &in); err != nil {
			return tool.Result{}, err
		}
		if err := r.external.Send(ctx, target, in.Message, true); err != nil {
			return tool.Result{}, err
		}
		if in.Wait {
			return r.wait(ctx, target)
		}
		return subagentResult(map[string]bool{"sent": true})
	case "answer":
		if info.Error != "" {
			return subagentResult(map[string]any{"state": subagentState(info), "text": info.Error})
		}
		return subagentResult(map[string]any{"state": subagentState(info), "text": info.Result})
	case "config":
		return subagentResult(info.row(true))
	case "stop":
		var in subagentStop
		if err := json.Unmarshal([]byte(c.Input), &in); err != nil {
			return tool.Result{}, err
		}
		if err := r.external.stop(ctx, target, in.Archive); err != nil {
			return tool.Result{}, err
		}
		return subagentResult(map[string]bool{"stopped": true})
	}
	return tool.Result{}, errors.New("external ACP settings are managed by the host")
}
func (r *routedSubagent) wait(ctx context.Context, target string) (tool.Result, error) {
	info, err := r.external.Wait(ctx, target, 0)
	if waitExpired(ctx, err) {
		return pendingTask(target, core.ToolLimitsFrom(ctx).TaskWait)
	}
	if err != nil {
		return tool.Result{}, err
	}
	if info.Error != "" {
		return subagentResult(map[string]string{"error": info.Error})
	}
	return subagentResult(map[string]string{"text": info.Result})
}
