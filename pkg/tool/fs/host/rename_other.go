//go:build !windows && !linux && !darwin

package host

import "clara/pkg/util/errs"

func renameNoReplace(from, to string) error {
	return errs.New(errs.CodeUnsupported, "atomic no-replace rename unavailable on this platform")
}
