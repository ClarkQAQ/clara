package id

import (
	"crypto/sha256"

	"go.jetify.com/typeid"
)

func New(prefix string) string {
	return typeid.Must(typeid.WithPrefix(prefix)).String()
}

// Derive produces a stable TypeID for a legacy identity and its application purpose.
func Derive(prefix, purpose, legacyKey string) string {
	sum := sha256.Sum256([]byte("clara-cloud/id/v1\x00" + prefix + "\x00" + purpose + "\x00" + legacyKey))
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return typeid.Must(typeid.FromUUIDBytesWithPrefix(prefix, sum[:16])).String()
}
