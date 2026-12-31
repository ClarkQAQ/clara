package storageapi

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"io/fs"
)

func ParseLibraryRevision(value string) (string, error) {
	if (len(value) != sha256.Size*2+2 && len(value) != sha512.Size*2+2) || value[0] != '"' || value[len(value)-1] != '"' {
		return "", fs.ErrInvalid
	}
	revision := value[1 : len(value)-1]
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fs.ErrInvalid
	}
	return revision, nil
}
