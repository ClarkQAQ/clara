package prompt

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"

	"clara/pkg/core"
	"clara/pkg/model"
)

// Projection describes the last prepared model input, separate from both
// transcript identity and usage calibration. It stores no message bodies.
type Projection struct {
	Route    string
	Tools    string
	Messages []string
	Report   PrefixReport
}

// PrefixReport measures local reuse potential. Actual cache reads are reported
// separately by the provider through model.Usage.
type PrefixReport struct {
	Reason           string
	PreviousMessages int
	MatchingMessages int
	MatchingTokens   int64
	AdditionalTokens int64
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
	next.Report = report
	w.Projection = next
	return report
}
