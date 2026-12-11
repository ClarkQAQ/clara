package blob

import (
	"context"
	"io/fs"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"go.jetify.com/typeid"
)

// ValidFileID reports whether raw is a well-formed public file ID.
func ValidFileID(raw string) bool {
	value, err := typeid.FromString(raw)
	return err == nil && value.Prefix() == "libfile"
}

// ResolveFileID looks up a file's database key. Callers authorize access separately.
func ResolveFileID(ctx context.Context, client *ent.Client, raw string) (int64, error) {
	if !ValidFileID(raw) {
		return 0, fs.ErrInvalid
	}
	node, err := client.File.Query().Where(file.PublicIDEQ(raw)).OnlyID(ctx)
	return node, fileError(err)
}

// PublicFileID returns the public ID assigned to an existing file.
func PublicFileID(ctx context.Context, client *ent.Client, node int64) (string, error) {
	value, err := client.File.Query().Where(file.IDEQ(node)).Select(file.FieldPublicID).String(ctx)
	return value, fileError(err)
}
