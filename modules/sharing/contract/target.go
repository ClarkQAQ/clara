// Package contract defines how another module shares a storage-backed resource.
package contract

import (
	"context"

	ent "clara/ent/cloud"
)

// Grant runs in the transaction that records the claim and consumes its place.
type Target struct {
	Summary func(*ent.File) (name, kind string, available bool)
	Access  func(context.Context, *ent.Client, *ent.File, string) (string, error)
	Grant   func(context.Context, *ent.Tx, *ent.File, string, string, int64) error
}
