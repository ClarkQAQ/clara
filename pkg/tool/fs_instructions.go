package tool

import (
	"clara/pkg/core"
	"clara/pkg/tool/fs"
	"context"
	"errors"
)

func (s *Files) rulesFor(ctx context.Context, path fs.Path, reading bool) (string, error) {
	source := s.InstructionsSource
	if source == nil {
		source = func(ctx context.Context, target fs.Path) (string, error) {
			return fs.Instructions(ctx, s.service.FS, target)
		}
	}
	text, err := source(ctx, path)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !reading && text != "" && s.rules[path] != text {
		return "", errors.New("Read the applicable project instructions before changing " + path.String() + ". Call fs_instructions with this path.")
	}
	return text, nil
}

func (s *Files) rememberRules(ctx context.Context, path fs.Path, rules, output string) {
	if !core.ToolLimitsFrom(ctx).FitsBatch(len(output)) {
		return
	}
	s.mu.Lock()
	s.rules[path] = rules
	s.mu.Unlock()
}

// Instructions shows the project rules that apply to a target path.
func (s *Files) Instructions() Tool {
	return Func(Definition{
		Name: "fs_instructions", Description: "Read project AGENTS.md or AGENTS.override.md rules for one path. This excludes global instructions supplied by the host.",
		OutputSchema: TextSchema(),
		Effects:      []Effect{EffectRead}, ParallelSafe: true,
	},
		func(ctx context.Context, input struct {
			Path string `json:"path" description:"File or directory to check. For a new file use its destination path."`
		}) (Result, error) {
			path, err := s.cleanPath(input.Path)
			if err != nil {
				return Result{}, err
			}
			text, err := s.rulesFor(ctx, path, true)
			if err != nil {
				return Result{}, err
			}
			s.rememberRules(ctx, path, text, text)
			if text == "" {
				text = "No project instructions apply to this path."
			}
			return Result{Type: "text", Content: text, Paged: true}, nil
		})
}
