package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

var (
	ErrTreeLimit       = errors.New("tree exceeds the entry or size limit")
	ErrVersionConflict = errors.New("tree has changed")
)

func versionFor(entries []fileEntry) string {
	if len(entries) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, item := range entries {
		var digest string
		if item.digest != nil {
			digest = *item.digest
		}
		_, _ = fmt.Fprintf(hash, "%q\x00%s\x00%d\x00%d\n", item.Path, digest, item.Mode, item.Modified.UnixMilli())
	}
	return hex.EncodeToString(hash.Sum(nil))
}
