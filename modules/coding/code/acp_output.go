package coding

import (
	"context"
	"errors"

	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	acp "github.com/coder/acp-go-sdk"
)

func (h Host) acpCommandOutput(ctx context.Context, req wire.Request, turn *session.Turn) (wire.CommandOutput, error) {
	var page wire.CommandOutput
	for _, cell := range turn.Cells {
		a := cell.Tool
		if a == nil || !a.Shell() && a.Name != "codemode" || a.CallID != req.CallID {
			continue
		}
		limit := core.ToolLimitsFrom(core.WithToolLimits(ctx, h.toolLimits(nil))).OutputBytes
		text, total, err := session.CommandOutputPage(ctx, h.Config.Home, *a, req.Offset, min(limit, core.ACPTextPage))
		if errors.Is(err, session.ErrOutputOffset) {
			return page, acp.NewInvalidParams(err.Error())
		}
		if err != nil {
			return page, err
		}
		return wire.CommandOutput{Offset: req.Offset, NextOffset: req.Offset + len(text), Bytes: total, Text: text,
			Running: a.Active(), Incomplete: a.OutputIncomplete}, nil
	}
	return page, acp.NewInvalidParams("unknown output call")
}
