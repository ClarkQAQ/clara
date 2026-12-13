package prompt

import "clara/pkg/model"

// Preview describes one active fragment or one change in the assembled request.
// Before is the one-based transcript index following the change. MessageCount+1
// identifies the end of the request, including previews without a pending input.
type Preview struct {
	Group, Kind, Source, Scope, Role, Text string
	Operation                              string
	Before                                 int64
}

// PrefixSummary describes the last prepared request. Inspection itself never
// records a projection or changes the comparison baseline.
type PrefixSummary struct {
	Reason                             string
	PreviousMessages, MatchingMessages int64
	MatchingTokens, AdditionalTokens   int64
	ChangedFragments, ChangedTokens    int64
}

func (w Window) LastPrefix() *PrefixSummary {
	if w.Projection == nil {
		return nil
	}
	report := w.Projection.Report
	summary := &PrefixSummary{
		Reason: report.Reason, PreviousMessages: int64(report.PreviousMessages), MatchingMessages: int64(report.MatchingMessages),
		MatchingTokens: report.MatchingTokens, AdditionalTokens: report.AdditionalTokens, ChangedFragments: int64(len(report.Changes)),
	}
	for _, change := range report.Changes {
		summary.ChangedTokens += change.Tokens
	}
	return summary
}

// Inspect reads a prepared window. Keep historical injections separate from
// the active snapshot so they never change transcript indexes or pagination.
func (w Window) Inspect(base string) (active, injections []Preview) {
	preview := func(f Fragment, before int64) Preview {
		return Preview{Group: Group(f), Kind: f.Kind, Source: f.Source, Scope: f.Scope,
			Role: string(f.Role), Text: f.Text, Before: before}
	}
	if base != "" {
		p := preview(Fragment{Kind: "base", Source: "prompt", Role: model.MessageRoleDeveloper, Text: base}, 1)
		active = append(active, p)
		p.Operation = "add"
		injections = append(injections, p)
	}
	positions := make(map[fragmentKey]int64, len(w.Snapshot))
	for _, entry := range w.Entries {
		for _, change := range entry.Changes {
			p := preview(change.Fragment, int64(entry.At)+1)
			p.Text = change.Render()
			if p.Text == "" {
				continue
			}
			p.Operation = change.Operation
			if p.Operation == "" {
				p.Operation = "add"
			}
			positions[key(change.Fragment)] = p.Before
			injections = append(injections, p)
		}
	}
	for _, f := range w.Snapshot {
		if f.Text != "" {
			active = append(active, preview(f, positions[key(f)]))
		}
	}
	return active, injections
}
