package prompt

import (
	"errors"
	"slices"

	"clara/pkg/core"
	"clara/pkg/model"
)

// CompactionPolicy uses token counts. A nil Compactor.Policy selects the defaults.
// Zero is an explicit value. A zero BackgroundTokens disables speculation.
type CompactionPolicy struct {
	ReserveTokens    int64
	BackgroundTokens int64
	KeepRecentTokens int64
}

func DefaultCompactionPolicy() CompactionPolicy {
	return CompactionPolicy{ReserveTokens: 16384, BackgroundTokens: 32768, KeepRecentTokens: 20000}
}

func (c Compactor) policy() CompactionPolicy {
	if c.Policy != nil {
		return *c.Policy
	}
	return DefaultCompactionPolicy()
}

func (p CompactionPolicy) Validate() error {
	if p.ReserveTokens < 0 || p.BackgroundTokens < 0 || p.KeepRecentTokens < 0 {
		return errors.New("compaction token counts must be non-negative")
	}
	return nil
}

// BlockingThreshold and BackgroundThreshold are exclusive upper bounds.
// Saturate at zero for windows smaller than the requested headroom.
func (c Compactor) BlockingThreshold() int64 {
	return max(0, c.BudgetTokens-c.policy().ReserveTokens)
}

func (c Compactor) BackgroundThreshold() int64 {
	return max(0, c.BlockingThreshold()-c.policy().BackgroundTokens)
}

func (c Compactor) tokens(estimate Estimate) int64 {
	if c.ActiveContextTokens != nil {
		return *c.ActiveContextTokens
	}
	if c.UsageEstimate > 0 && c.UsageTokens > 0 {
		return max(0, c.UsageTokens+estimate.Tokens-c.UsageEstimate)
	}
	return estimate.Tokens
}

// Reached tests the complete projected request, including unsent input.
func (c Compactor) Reached(estimate Estimate) bool {
	return c.Force || c.BudgetBytes > 0 && estimate.Bytes > c.BudgetBytes ||
		c.BudgetTokens > 0 && c.tokens(estimate) > c.BlockingThreshold()
}

// recentCut walks back to the retention target, then uses the next legal
// boundary. A steering message between parallel results is not a legal cut.
func recentCut(history []model.Message, keep int64) int {
	start, _ := core.HandoffBoundary(history)
	for i := len(history) - 1; i >= start; i-- {
		if handoffMessage(history[i]) {
			start = i + 1
			break
		}
	}
	at := len(history)
	for at > start {
		at--
		var n int
		for _, part := range history[at].Content {
			n += visiblePartBytes(part)
		}
		keep -= tokensForBytes(n)
		if keep <= 0 {
			break
		}
	}
	if keep > 0 {
		return 0
	}
	// completeTools already verified IDs and order. Count outstanding calls
	// to find intact groups without rescanning each potential prefix.
	open, last := 0, 0
	for i := start; i < len(history); i++ {
		message := history[i]
		if open == 0 && (message.Role == model.MessageRoleUser || message.Role == model.MessageRoleAssistant) {
			last = i
			if i >= at {
				break
			}
		}
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				open++
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && !result.ProviderExecuted {
				open--
			}
		}
	}
	if last <= start || !slices.ContainsFunc(history[start:last], summaryHistoryItem) {
		return 0
	}
	return last
}
