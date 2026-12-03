package tool

import (
	"context"
	"fmt"
	"strings"

	"clara/pkg/tool/fs/hashline"
)

const readOutputLimit = 512 << 10

func (s *Files) Read() Tool {
	type input struct {
		Path     string `json:"path" description:"file path"`
		Anchored bool   `json:"anchored,omitempty" description:"add a Hashline snapshot tag and line numbers"`
		Offset   int    `json:"offset,omitempty" description:"1-based first line to show"`
		Limit    int    `json:"limit,omitempty" description:"maximum lines to show"`
	}
	return Func(Definition{
		Name:        "read",
		Description: "Read a text file, up to 8 MiB. Set anchored=true before using edit: copy the first line ([path#TAG]) into edit input, and use the visible line numbers without their trailing colons. offset is a 1-based line number; limit is a line count. Ranges do not increase the 8 MiB snapshot limit.",
		Effects:     []Effect{EffectRead}, ParallelSafe: true, OutputLimit: readOutputLimit,
	}, func(ctx context.Context, in input) (Result, error) {
		target, err := s.cleanPath(in.Path)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		rules, err := s.rulesFor(ctx, target, true)
		if err != nil {
			return Result{}, err
		}
		view, err := s.service.View(ctx, target, readLimit)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if view.Entry.IsDir {
			return ErrorResult("path is a directory. Use list."), nil
		}
		if view.Binary {
			return ErrorResult("file is binary. Use image_view for images or document tools for office files."), nil
		}
		if in.Anchored && view.Truncated {
			return ErrorResult("file exceeds the 8 MiB anchored snapshot limit. offset and limit do not reduce snapshot size. Use anchored=false for inspection; editing requires a host capability that supports this file size."), nil
		}
		text := view.Text
		offset := in.Offset
		if offset <= 0 {
			offset = 1
		}
		var lines []string
		if in.Anchored {
			parsed, err := hashline.ParseText(text)
			if err != nil {
				return ErrorResult(err.Error()), nil
			}
			lines = parsed.Lines
		} else if text != "" {
			lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		}
		if offset > max(1, len(lines)) {
			return ErrorResult(fmt.Sprintf("offset %d is beyond the %d-line file", offset, len(lines))), nil
		}
		end := len(lines)
		if in.Limit > 0 && in.Limit < end-(offset-1) {
			end = offset - 1 + in.Limit
		}
		if !in.Anchored {
			result := strings.Join(lines[offset-1:end], "\n")
			if view.Truncated {
				result += "\n[file truncated]"
			}
			if rules != "" {
				result += "\n\nApplicable project instructions:\n" + rules
			}
			return TextResult(result), nil
		}
		const truncated = "\n[range truncated]"
		budget := min(450<<10, readOutputLimit-anchorHeaderBytes(target)-len(truncated))
		if budget < 0 {
			return ErrorResult("path is too long to show an anchored snapshot"), nil
		}
		visibleEnd, _ := fitAnchorRows(lines, offset-1, end, budget)
		result := s.anchoredSection(target, text, lines, offset-1, visibleEnd)
		if visibleEnd < end {
			result += truncated
		}
		if rules != "" {
			result += "\n\nApplicable project instructions:\n" + rules
		}
		return TextResult(result), nil
	})
}
