// Package contract defines how another module shares a storage-backed resource.
package contract

import (
	"context"

	ent "clara/ent/cloud"
)

// Grant runs in the transaction that records the claim and consumes its place.
type Target struct {
	// IDField names the string field contributed to ShareTarget and ShareLinkPreview.
	// Resolve authorizes management and returns the owned backing node.
	IDField  string
	Resolve  func(context.Context, *ent.Client, string, string) (*ent.File, error)
	Describe func(context.Context, *ent.Client, *ent.File) (name, kind, id string, err error)
	Changed  func(context.Context, *ent.Tx, *ent.File, string) error
	Summary  func(*ent.File) (name, kind string, available bool)
	Access   func(context.Context, *ent.Client, *ent.File, string) (string, error)
	Grant    func(context.Context, *ent.Tx, *ent.File, string, string, int64) error
}
