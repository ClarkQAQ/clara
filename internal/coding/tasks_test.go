package coding

import (
	"testing"

	"clara/pkg/tool"
)

func TestTaskRouterLocalNameWithACPPrefix(t *testing.T) {
	local := tool.NewTaskManager(nil, 1, 1).Scope(t.Context(), "", tool.ScopeOptions{})
	router := taskRouter{local: local, external: tool.NewACPTaskBackend(nil, 1)}
	if router.backend(t.Context(), "acp_helper") != local {
		t.Fatal("a name prefix routed a local task to ACP")
	}
}
