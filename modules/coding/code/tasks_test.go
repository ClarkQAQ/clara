package coding

import (
	"testing"

	"clara/pkg/tool/subagent"
)

func TestTaskRouterLocalNameWithACPPrefix(t *testing.T) {
	local := subagent.NewManager(nil, 1, 1).Scope(t.Context(), "", subagent.ScopeOptions{})
	router := taskRouter{local: local, external: subagent.NewACPBackend(nil, 1)}
	if router.backend(t.Context(), "acp_helper") != local {
		t.Fatal("a name prefix routed a local task to ACP")
	}
}
