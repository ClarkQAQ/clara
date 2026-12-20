// Package id creates TypeIDs shared by Clara Cloud and Clara Code.
// New and Derive panic if the prefix is invalid under the TypeID specification.
package id

import (
	"crypto/sha256"

	"go.jetify.com/typeid"
)

// New returns a UUIDv7 TypeID with an optional prefix.
func New(prefix string) string {
	return typeid.Must(typeid.WithPrefix(prefix)).String()
}

// Derive returns a stable UUIDv8 TypeID for a purpose and key.
func Derive(prefix, purpose, key string) string {
	sum := sha256.Sum256([]byte("clara-cloud/id/v1\x00" + prefix + "\x00" + purpose + "\x00" + key))
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return typeid.Must(typeid.FromUUIDBytesWithPrefix(prefix, sum[:16])).String()
}
