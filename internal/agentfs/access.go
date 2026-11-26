package agentfs

import "context"

type operationKey struct{}

func WithOperationID(ctx context.Context, operation string) context.Context {
	return context.WithValue(ctx, operationKey{}, operation)
}

func OperationID(ctx context.Context) string {
	operation, _ := ctx.Value(operationKey{}).(string)
	return operation
}
