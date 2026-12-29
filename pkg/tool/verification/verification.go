// Package verification records independent reviews and recovers accepted script verdicts.
package verification

import (
	"context"
	"errors"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type Verdict struct {
	Status   string `json:"status" enum:"passed,needs_work,blocked,waiting"`
	Evidence string `json:"evidence" description:"Nonblank evidence, gap, blocker or reason to wait in the user's language."`
	DelayMS  int64  `json:"delay_ms,omitempty" description:"Required and positive for waiting. Milliseconds until recheck, ignored otherwise."`
}

func (v Verdict) Validate() error {
	if strings.TrimSpace(v.Evidence) == "" {
		return errors.New("evidence must include the verification result or blocker")
	}
	switch v.Status {
	case "passed", "needs_work", "blocked":
	case "waiting":
		if v.DelayMS <= 0 {
			return errors.New("status waiting requires a positive delay_ms in milliseconds")
		}
	default:
		return errors.New("status must be passed, needs_work, blocked or waiting")
	}
	return nil
}

const Name = "clara__verification__report"

func Report() tool.Tool {
	return tool.Func(tool.Definition{Name: Name, OutputSchema: tool.TextSchema(), Description: "Submit the independent final evaluation. Include evidence and concrete missing work. End this verification.", Effects: []tool.Effect{tool.EffectState}}, func(ctx context.Context, v Verdict) (tool.Result, error) {
		if err := v.Validate(); err != nil {
			return tool.Result{}, err
		}
		out := model.WithResponseMetadata(tool.TextResult("Evaluation recorded."), v)
		out.StopTurn = true
		return out, nil
	})
}

const Instructions = "Independently check the proposal against the request and criteria. Inspect relevant evidence and run checks. Do not implement fixes. Follow read cursors for the full brief. " +
	"In codemode, finish with return await tools.clara__verification__report({status, evidence}). Use passed only if all requirements are supported, needs_work for actionable gaps, waiting for an external process (include a positive delay_ms), or blocked for an unresolved dependency. Give evidence in the user's language.\n"

// Result reads the first accepted verdict in dispatch order after the final step
// completes. Parallel callbacks must not publish or overwrite a verdict.
func Result(result *core.AgentResult) string {
	if len(result.Steps) == 0 {
		return ""
	}
	last := result.Steps[len(result.Steps)-1]
	for _, receipt := range last.Content.ToolResults() {
		if receipt.ToolName != "codemode" || !receipt.StopTurn || receipt.ProviderExecuted || receipt.Result == nil || receipt.Result.GetType() == model.ToolResultContentTypeError {
			continue
		}
		script := core.ScriptDetails(receipt.ClientMetadata)
		if !script.Complete {
			continue
		}
		for _, call := range script.Calls {
			if call.Name == Name && call.Stop && !call.Rejected && call.Error == "" {
				return call.Metadata
			}
		}
	}
	return ""
}
