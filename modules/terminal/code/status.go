package terminal

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/devices/code"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tui"
	"clara/pkg/util/localtime"
)

func tokenCount(count int64) string {
	count = max(0, count)
	if count < 1000 {
		return fmt.Sprint(count)
	}
	value, suffix := float64(count)/1000, "K"
	for _, unit := range []struct {
		scale  int64
		suffix string
	}{{1_000_000, "M"}, {1_000_000_000, "B"}, {1_000_000_000_000, "T"}} {
		if count >= unit.scale {
			value, suffix = float64(count)/float64(unit.scale), unit.suffix
		}
	}
	decimals := 0
	if value < 10 {
		decimals = 2
	} else if value < 100 {
		decimals = 1
	}
	formatted := fmt.Sprintf("%.*f", decimals, value)
	if strings.Contains(formatted, ".") {
		formatted = strings.TrimRight(strings.TrimRight(formatted, "0"), ".")
	}
	return formatted + suffix
}

func contextPercent(used, window int64) int64 {
	const baseline = 12000
	if window <= baseline {
		return 100
	}
	remaining := float64(max(0, window-baseline-max(0, used-baseline))) / float64(window-baseline) * 100
	return 100 - int64(math.Round(min(100, max(0, remaining))))
}

func (a *app) contextLabel() string {
	meta := a.conv.Store.Meta()
	window := a.host.Config.Models[meta.Model].ContextWindow
	var used int64
	var prefix string
	switch {
	case meta.LastUsage != nil:
		used = meta.LastUsage.TotalTokens
	case meta.ContextTokens != nil:
		used, prefix = *meta.ContextTokens, "≈"
	default:
		if window > 0 {
			return "?/" + tokenCount(window) + " (unknown)"
		}
		return "context unknown"
	}
	if window <= 0 {
		return prefix + tokenCount(used) + " tokens"
	}
	return fmt.Sprintf("%s%s/%s (%d%%)", prefix, tokenCount(used), tokenCount(window), contextPercent(used, window))
}

func (a *app) status() string {
	if a.hint != "" {
		return a.hint
	}
	state := "Ready"
	if a.op != nil {
		state = a.opLabel + "…"
	} else if a.run != nil {
		state = "Working"
	}
	if a.conv == nil {
		return state
	}
	meta := a.conv.Store.Meta()
	fields := a.host.Config.TUI.StatusLine
	if fields == nil {
		fields = []string{"state", "model", "context", "directory"}
	}
	effort := runtimeLabel(meta.RuntimeMode, a.conv.ModeEffort(a.mode))
	if a.run != nil && meta.RuntimeMode == core.Persistent {
		effort = ""
	}
	labels := map[string]string{"state": state, "model": modelWithProvider(meta, effort), "context": a.contextLabel(), "directory": filepath.Base(a.space.Root)}
	labels["session_cache_efficiency"] = cacheLabel("Session cache", meta.SessionCache)
	round := "Last round cache"
	if a.run != nil {
		round = "Round cache"
	}
	labels["round_cache_efficiency"] = cacheLabel(round, meta.RoundCache)
	var items []string
	for _, field := range fields {
		if label := labels[field]; label != "" {
			items = append(items, label)
		}
	}
	return tui.SingleLine(strings.Join(items, " · "))
}

func (a *app) runStatus(plan *session.Plan) string {
	labels := []string{persistentLabel}
	if a.runHasPlan {
		labels = []string{"Implementing plan", "Plan"}
	} else if a.mode == prompt.Plan {
		labels = []string{"Plan mode · " + persistentLabel, "Plan"}
	}
	var duration time.Duration
	if a.runHasPlan && plan != nil && plan.DurationMS != nil {
		duration = plan.ExecutionDuration(time.Now())
	} else if !a.activity.started.IsZero() {
		duration = time.Since(a.activity.started)
	}
	elapsed := elapsedCompact(duration)
	for _, name := range labels {
		if right := name + " · " + elapsed; tui.Width(right) <= a.view.Width {
			return right
		}
	}
	return tui.Truncate(elapsed, a.view.Width)
}

func (a *app) rightStatus() string {
	p := &a.view
	var label string
	if a.conv != nil {
		meta := a.conv.Store.Meta()
		if a.run != nil && (a.runHasPlan || meta.RuntimeMode == core.Persistent) {
			return a.runStatus(meta.Plan)
		}
		if meta.PendingPlan == nil && meta.Plan != nil && (meta.Plan.Status == session.PlanPaused || meta.Plan.Status == session.PlanBlocked) {
			label = planStatusLabel(meta.Plan)
		}
	}
	compact := label
	right := compact
	if a.mode == prompt.Plan {
		compact, right = "Plan mode", "Plan mode"
		if label != "" {
			compact += " · " + label
			right = compact
		} else if a.run == nil && a.op == nil {
			if hint := a.hints("Shift+Tab"); hint != "" {
				right += " (" + hint + " to cycle)"
			}
		}
	}
	if label != "" && a.run == nil && a.op == nil {
		right += " (/plan continue)"
	}
	if tui.Width(right)+24 > p.Width {
		right = compact
	}
	if a.mode == prompt.Plan && tui.Width(right) > p.Width {
		switch {
		case label != "" && tui.Width("Plan · "+label) <= p.Width:
			right = "Plan · " + label
		case label != "" && tui.Width(label) <= p.Width:
			right = label
		case tui.Width("Plan mode") <= p.Width:
			right = "Plan mode"
		default:
			right = "Plan"
		}
	}
	return tui.Truncate(right, p.Width)
}

func (a *app) statusLine() string {
	p := &a.view
	right := a.rightStatus()
	available := max(0, p.Width-tui.Width(right))
	gap := 0
	if right != "" && available > 0 {
		gap = min(2, available)
		available -= gap
	}
	left := tui.Truncate("  "+a.status(), available)
	spaces := max(gap, p.Width-tui.Width(left)-tui.Width(right))
	return p.Style(tui.Dim, left) + strings.Repeat(" ", spaces) + p.Style(tui.Purple, right)
}

func planStatusLabel(plan *session.Plan) string {
	if plan == nil {
		return ""
	}
	switch plan.Status {
	case session.PlanActive:
		return "Executing"
	case session.PlanPaused:
		return "Paused"
	case session.PlanBlocked:
		return "Blocked"
	case session.PlanCompleted:
		return "Completed"
	case session.PlanStopped:
		return "Stopped"
	default:
		return ""
	}
}

func (a *app) showStatus() {
	now := time.Now()
	meta := a.conv.Store.Meta()
	total := "unknown"
	if tokens := meta.TotalUsage.TotalTokens + meta.SuggestionUsage.TotalTokens; tokens > 0 {
		total = tokenCount(tokens)
		if meta.UsageIncomplete {
			total = "≥" + total
		}
	}
	profile, available := a.host.Config.Models[meta.Model]
	connection := a.host.Config.Connection()
	cloud := "signed out"
	if login, err := deviceagent.ReadSession(a.host.Config.Home); err != nil {
		cloud = a.host.Config.Redact(err.Error())
	} else if login.Token != "" {
		cloud = "signed in · " + login.Instance
	}
	provider := meta.Provider
	cloudModel := provider != "" && provider == a.host.Config.CloudProvider
	if cloudModel {
		provider = connection.Name + " · " + provider
	}
	mode := "Agent"
	if a.mode == prompt.Plan {
		mode = "Plan"
	}
	if meta.RuntimeMode != "" {
		mode += " · " + runtimeLabel(meta.RuntimeMode, "")
	}
	policy := a.host.Config.CompactionPolicy(profile)
	budget := prompt.Compactor{BudgetTokens: profile.WindowTokens(), Policy: &policy}
	var background *int64
	if policy.BackgroundTokens > 0 {
		background = new(budget.BackgroundThreshold())
	}
	compaction := fmt.Sprintf("%s · keep %d recent tokens", compactionThresholds(budget.BlockingThreshold(), background), policy.KeepRecentTokens)
	if profile.ContextWindow <= 0 {
		compaction += " (estimated 256K-token window)"
	}
	lines := []string{
		"Session  " + meta.ID, "Directory  " + a.space.Cwd, "Project  " + a.space.Root,
		"Local time  " + localtime.DateTime(now), "Time zone  " + localtime.Zone(now),
		"Provider  " + provider, "Clara Cloud  " + cloud,
		"Model  " + meta.Model,
	}
	if a.host.Config.Theme != "" {
		lines = append(lines, "Theme  "+a.host.Config.Theme)
	}
	for _, kind := range slices.Sorted(maps.Keys(a.host.Config.Resources)) {
		paths := a.host.Config.Resources[kind]
		for _, name := range slices.Sorted(maps.Keys(paths)) {
			lines = append(lines, kind+"/"+name+"  "+paths[name])
		}
	}
	if !available {
		lines = append(lines, "Model unavailable · /model")
	} else {
		if cloudModel {
			lines = append(lines, fmt.Sprintf("Cloud context window  %d", profile.ContextWindow))
		} else {
			lines = append(lines, fmt.Sprintf("Provider authentication  configured=%t", connection.APIKey != ""))
		}
		lines = append(lines, fmt.Sprintf("Images  %t", profile.Images()), compaction,
			fmt.Sprintf("Capabilities  reasoning=%v · output=%d · parallel=%s · summary=%s · verbosity=%s", profile.Levels(), profile.MaxOutputTokens, parallelLabel(profile.SupportsParallelToolCalls), profile.DefaultReasoningSummary, profile.DefaultVerbosity))
	}
	lines = append(lines,
		"Configuration sources  "+strings.Join(a.host.Config.Sources, " → "), "Mode  "+mode,
		"Agent effort  "+cmp.Or(a.conv.ModeEffort(prompt.Execute), "model default"), "Plan effort  "+cmp.Or(a.conv.ModeEffort(prompt.Plan), "model default"),
		fmt.Sprintf("Disable Plan mode on approval  %t", setting.Enabled(a.host.Config.DisablePlanModeOnApproval)),
		"Context  "+a.contextLabel(), "Total usage  "+total+" tokens",
		cacheLabel("Session cache", meta.SessionCache), cacheLabel("Round / last round cache", meta.RoundCache),
		fmt.Sprintf("MCP  %d configured servers", len(a.conv.MCPStatuses())),
	)
	if meta.SuggestionCache.Requests > 0 {
		lines = append(lines, "Prompt suggestions  "+tokenCount(meta.SuggestionUsage.TotalTokens)+" tokens",
			cacheLabel("Prompt suggestion cache", meta.SuggestionCache))
	}
	if plan := meta.Plan; plan != nil {
		lines = append(lines, "Plan  "+planStatusLabel(plan), plan.Objective)
		if plan.Summary != "" {
			lines = append(lines, plan.Summary)
		}
	}
	a.view.message("notice", strings.Join(lines, "\n"))
}

func cacheLabel(label string, usage session.CacheUsage) string {
	if efficiency, ok := usage.Efficiency(); ok {
		return fmt.Sprintf("%s %.1f%%", label, efficiency)
	}
	return label + " unknown"
}

func parallelLabel(value *bool) string {
	if value == nil {
		return "default"
	}
	return fmt.Sprint(*value)
}

func compactionThresholds(blocking int64, background *int64) string {
	stage := "off"
	if background != nil {
		stage = fmt.Sprintf("> %d", *background)
	}
	return fmt.Sprintf("Auto-compaction  background %s · blocking > %d", stage, blocking)
}
