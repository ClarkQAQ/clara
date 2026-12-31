// Package toolpolicy applies named overrides after each role selects its tools.
package toolpolicy

import "clara/pkg/tool"

type Override func(tool.Tool) tool.Tool

func Apply(items []tool.Tool) {
	if len(overrides) == 0 {
		return
	}
	for i, item := range items {
		if replace := overrides[item.Info().Name]; replace != nil {
			items[i] = replace(item)
		}
	}
}
