package gobash_test

import (
	"testing"

	_ "clara-cloud/pkg/go-bash/builtins"
	"clara-cloud/pkg/go-bash/internal/cmpfixture"
)

// TestPhase12ProcInfoFixtures runs the spec process-info comparison
// fixtures. Each pins one acceptance criterion: $$ → procInfo.PID,
// $PPID → procInfo.PPID, $BASHPID per-subshell counter, and
// /proc/self/status byte-exact template content.
func TestPhase12ProcInfoFixtures(t *testing.T) {
	cmpfixture.RunDir(t, "internal/testdata/fixtures/procinfo")
}
