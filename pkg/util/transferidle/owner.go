package transferidle

import "context"

type ownerKey struct{}

// WithOwner marks operations whose caller already controls the entire lifetime.
func WithOwner(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerKey{}, true)
}

func Owned(ctx context.Context) bool { return ctx.Value(ownerKey{}) == true }
