package host

import "clara/pkg/core"

func ValidRuntime(mode string, personal bool) bool {
	return core.ValidRuntime(mode) && (!personal || mode == "")
}
