package endpoint

import (
	"context"
	"fmt"
)

func ErrorType(err error) string { return fmt.Sprintf("%T", err) }

type WebOriginKey struct{}

func RequestWebOrigin(ctx context.Context) string {
	origin, _ := ctx.Value(WebOriginKey{}).(string)
	return origin
}
