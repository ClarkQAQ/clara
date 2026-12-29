package files

import (
	"context"
	"crypto/sha256"
	"fmt"

	"clara/pkg/core"
	"clara/pkg/tool/fs"
)

func (s *Files) rulesFor(ctx context.Context, path fs.Path, reading bool) (string, error) {
	source := s.InstructionsSource
	if source == nil {
		source = func(ctx context.Context, target fs.Path) (string, error) {
			return fs.Instructions(ctx, s.service.FS, target)
		}
	}
	rules, err := source(ctx, path)
	if err != nil || reading || rules == "" {
		return rules, err
	}
	key := sha256.Sum256([]byte(rules))
	s.mu.Lock()
	seen := s.rules[key]
	s.mu.Unlock()
	if !seen {
		return "", fmt.Errorf("cannot change %s. Read the applicable project instructions using read on the closest AGENTS.override.md or AGENTS.md", path)
	}
	return rules, nil
}

// The rendered chain includes the canonical rule paths. Reading an instruction
// file also covers new siblings that inherit the exact same revision.
func (s *Files) rememberRules(ctx context.Context, rules, output string) {
	if rules == "" || !core.ToolLimitsFrom(ctx).FitsBatch(len(output)) {
		return
	}
	key := sha256.Sum256([]byte(rules))
	s.mu.Lock()
	s.rules[key] = true
	s.mu.Unlock()
}
