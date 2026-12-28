package coding

import (
	"context"
	"unicode/utf8"

	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	acp "github.com/coder/acp-go-sdk"
)

func (h Host) acpCommandOutput(ctx context.Context, req wire.Request, turn *session.Turn) (wire.CommandOutput, error) {
	var page wire.CommandOutput
	for _, cell := range turn.Cells {
		a := cell.Tool
		if a == nil || a.Name != "bash" && a.Name != "codemode" || a.CallID != req.CallID {
			continue
		}
		text, err := session.CommandOutput(ctx, h.Config.Home, *a)
		if err != nil {
			return page, err
		}
		start := req.Offset
		if start < 0 || start > len(text) || start < len(text) && !utf8.RuneStart(text[start]) {
			return page, acp.NewInvalidParams("invalid output byte offset")
		}
		end := start + min(len(text)-start, max(utf8.UTFMax, core.ToolLimitsFrom(core.WithToolLimits(ctx, h.toolLimits(nil))).OutputBytes))
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		return wire.CommandOutput{Offset: start, NextOffset: end, Bytes: len(text), Text: text[start:end], Running: a.Active(), Incomplete: a.OutputIncomplete}, nil
	}
	return page, acp.NewInvalidParams("unknown output call")
}
