package agentfs

import "context"

// Access identifies an authorized node returned by a workspace operation.
type Access struct {
	Path  string
	ID    string
	Trash bool
}

type accessKey struct{}

type workspaceAccess struct {
	operation string
	observe   func(Access)
}

func WithWorkspaceAccess(ctx context.Context, operation string, observe func(Access)) context.Context {
	return context.WithValue(ctx, accessKey{}, workspaceAccess{operation: operation, observe: observe})
}

func observeAccess(ctx context.Context, path, id string) {
	ObserveAccess(ctx, Access{Path: path, ID: id})
}

func ObserveAccess(ctx context.Context, entry Access) {
	access, _ := ctx.Value(accessKey{}).(workspaceAccess)
	if access.observe != nil {
		access.observe(entry)
	}
}

func hasAccessObserver(ctx context.Context) bool {
	access, _ := ctx.Value(accessKey{}).(workspaceAccess)
	return access.observe != nil
}

func OperationID(ctx context.Context) string {
	access, _ := ctx.Value(accessKey{}).(workspaceAccess)
	return access.operation
}
