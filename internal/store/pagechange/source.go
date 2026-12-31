package pagechange

import (
	"context"

	ent "clara/ent/cloud"
)

// Source attaches account-scoped change events for string-keyed entities.
type Source func() Definition
type Definition struct {
	Topic  string
	Attach func(*ent.Client, ent.Hook)
	Owners func(context.Context, *ent.Client, []string) ([]string, error)
}
