package prompt

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Projection describes the last prepared model input, separate from both
// transcript identity and usage calibration. It stores no message bodies.
type Projection struct {
	Route          string
	Tools          string
	Messages       []string
	Report         PrefixReport
	ReportedTokens int64 `json:",omitempty"`
	Estimated      bool  `json:",omitempty"`
}

// PrefixReport measures local reuse potential. Actual cache reads are reported
// separately by the provider through model.Usage.
type PrefixReport struct {
	Reason           string
	PreviousMessages int
	MatchingMessages int
	MatchingTokens   int64
	AdditionalTokens int64
	assistantTokens  int64
	Changes          []FragmentDelta `json:",omitempty"`
}

type FragmentDelta struct {
	Kind      string
	Operation string
	Tokens    int64
}

func projectionDigest(value any) string {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(value); err != nil {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(h.Sum(nil))
}

// Observe compares the already projected request with its predecessor.
// Local-only message metadata and tool execution settings do not affect it.
func (w *Window) Observe(messages []model.Message, definitions []model.ToolInfo, route string) PrefixReport {
	messages = core.HandoffMessages(messages)
	previous := w.Projection
	next := &Projection{Route: digest(route), Tools: projectionDigest(definitions), Messages: make([]string, 0, len(messages))}
	report := PrefixReport{Reason: "initial"}
	if previous != nil {
		report.PreviousMessages = len(previous.Messages)
		switch {
		case next.Tools == "" || previous.Tools != next.Tools:
			report.Reason = "tools"
		case previous.Route != next.Route:
			report.Reason = "route"
		default:
			report.Reason = "append"
		}
	}
	for i, m := range messages {
		contextual := m.Metadata != nil && m.Metadata.Kind == "context"
		m.Metadata = nil
		sum := projectionDigest(m)
		next.Messages = append(next.Messages, sum)
		var size int
		for _, p := range m.Content {
			size += visiblePartBytes(p)
		}
		cost := tokensForBytes(size)
		if report.Reason == "append" && i < report.PreviousMessages {
			if sum != "" && previous.Messages[i] == sum {
				report.MatchingMessages++
				report.MatchingTokens += cost
				continue
			}
			report.Reason = "message"
			if contextual {
				report.Reason = "context"
			}
		}
		if i == report.PreviousMessages && m.Role == model.MessageRoleAssistant {
			report.assistantTokens = cost
		}
		report.AdditionalTokens += cost
	}
	if report.Reason == "append" && report.MatchingMessages < report.PreviousMessages {
		report.Reason = "truncated"
	}
	for _, change := range w.changes {
		op := change.Operation
		if op == "" {
			op = "add"
		}
		report.Changes = append(report.Changes, FragmentDelta{Kind: change.Fragment.Kind, Operation: op, Tokens: tokensForBytes(len(change.Render()))})
	}
	// Keep the last metered prefix when a successful response omits usage.
	// Its output must then be counted when it first appears in history.
	if tokens := w.CalibratedTokens(report); tokens != nil {
		next.ReportedTokens, next.Estimated = *tokens, true
	}
	next.Report = report
	next.Report.assistantTokens = 0
	w.Projection = next
	return report
}

// RecordUsage associates a completed response with the exact projection it used.
func (w *Window) RecordUsage(usage model.Usage) {
	if w.Projection == nil {
		return
	}
	if usage.TotalTokens <= 0 && usage.InputTokens <= 0 && usage.CacheReadTokens <= 0 {
		return
	}
	p := *w.Projection
	p.ReportedTokens, p.Estimated = usage.TotalTokens, false
	if p.ReportedTokens <= 0 && (usage.InputTokens > 0 || usage.CacheReadTokens > 0) {
		p.ReportedTokens = usage.InputTokens + usage.CacheReadTokens + usage.OutputTokens
	}
	w.Projection = &p
}

// CalibratedTokens adds only new input to the previous provider total. A changed
// route, catalog or prefix invalidates the count, including after compaction.
func (w Window) CalibratedTokens(report PrefixReport) *int64 {
	if w.Projection == nil || w.Projection.ReportedTokens <= 0 || report.Reason != "append" {
		return nil
	}
	base := w.Projection.ReportedTokens
	added := report.AdditionalTokens
	if !w.Projection.Estimated {
		added -= report.assistantTokens
	}
	return new(base + min(math.MaxInt64-base, added))
}
