package tool

import (
	"context"
	"errors"

	"clara/pkg/tool/fs/hashline"
)

const editOutputLimit = 16 << 20

func (s *Files) Edit() Tool {
	type input struct {
		Input string `json:"input" description:"newline-separated Hashline sections, each starting with the exact [path#TAG] header from an anchored read or edit result"`
	}
	return Func(Definition{
		Name: "edit",
		Description: `Edit existing text with Hashline. Start with an anchored read for the target lines, then copy its first line ([path#TAG]) verbatim into input. ` +
			`Use visible line numbers without the trailing colon. Ranges are inclusive: PUT 12.=12: replaces line 12; PUT 12.=14: replaces lines 12 through 14. ` +
			`PUT <12: inserts before line 12, PUT >12: inserts after it, and PUT >$: appends. Follow each literal PUT with one + prefixed row per new line (a lone + inserts a blank line). ` +
			`Delete line 12 with CUT 12.=12 or lines 12 through 14 with CUT 12.=14. CUT has no trailing colon or body. REM deletes the file; MV destination moves it. ` +
			`For follow-up edits, use the latest header and the returned line numbers or mappings for previously seen lines. When an error returns a current snapshot, rebuild the edit from it. Call read with anchored=true for any missing target lines.`,
		Effects: []Effect{EffectWrite}, OutputLimit: editOutputLimit,
	}, func(ctx context.Context, in input) (Result, error) {
		patch, err := hashline.Parse(in.Input)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		for _, section := range patch.Sections {
			for _, raw := range []string{section.Path, section.File.MoveTo} {
				if raw == "" {
					continue
				}
				target, err := s.cleanPath(raw)
				if err != nil {
					return Result{}, err
				}
				if _, err := s.rulesFor(ctx, target, false); err != nil {
					return ErrorResult(err.Error()), nil
				}
			}
		}
		result, err := s.editor.Apply(ctx, in.Input)
		for _, f := range result.Files {
			change := taskEdit{from: string(f.Path), to: string(f.Path), before: f.Original, after: f.Text}
			switch {
			case f.Remove:
				change.to, change.after = "", ""
			case f.MoveTo != "":
				change.to = string(f.MoveTo)
			case f.NoChange:
				continue
			}
			trackTaskEdit(ctx, change)
		}
		rendered := hashline.Render(result)
		if err != nil {
			message := err.Error()
			if rendered != "" {
				message += "\n" + rendered
			}
			var anchor *hashline.AnchorError
			if errors.As(err, &anchor) {
				rows := max(0, hashline.MaxPreviewLines-result.PreviewLines)
				bytes := min(hashline.MaxPreviewBytes-result.PreviewBytes, editOutputLimit-len(message))
				message += s.editRecovery(ctx, anchor, rows, bytes)
			}
			return ErrorResult(message), nil
		}
		return TextResult(rendered), nil
	})
}
