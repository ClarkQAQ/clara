package setting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func resourcePaths(ctx context.Context, roots ...string) (map[string]map[string]string, error) {
	resources := make(map[string]map[string]string)
	for _, kind := range []struct{ name, suffix string }{
		{"prompts", ".md"}, {"themes", ".json"}, {"extensions", ""},
	} {
		paths := make(map[string]string)
		for _, root := range roots {
			dir := filepath.Join(root, kind.name)
			entries, err := os.ReadDir(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, entry := range entries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				name := entry.Name()
				if strings.HasPrefix(name, ".") || (kind.suffix != "" && entry.IsDir()) {
					continue
				}
				if key, ok := strings.CutSuffix(name, kind.suffix); ok {
					paths[key] = filepath.Join(dir, name)
				}
			}
		}
		if len(paths) != 0 {
			resources[kind.name] = paths
		}
	}
	return resources, nil
}
