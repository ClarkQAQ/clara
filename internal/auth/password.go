package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters of a stored password hash. The encoded form carries
// them, so raising them later does not invalidate existing hashes.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// ErrPassword reports a hash that cannot be parsed or does not match.
var ErrPassword = errors.New("password does not match")

// HashPassword returns the encoded Argon2id hash of a password.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: entropy unavailable: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword reports whether a password matches a stored hash.
func VerifyPassword(encoded, password string) bool {
	params, ok := parsePasswordHash(encoded)
	if !ok {
		return false
	}
	got := argon2.IDKey([]byte(password), params.salt, params.time, params.memory, params.threads, uint32(len(params.key)))
	return subtle.ConstantTimeCompare(got, params.key) == 1
}

type passwordHashParameters struct {
	time, memory uint32
	threads      uint8
	salt, key    []byte
}

func parsePasswordHash(encoded string) (params passwordHashParameters, ok bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" {
		return params, false
	}
	var version int
	if _, err := fmt.Sscanf(parts[1], "v=%d", &version); err != nil || version != argon2.Version {
		return params, false
	}
	if _, err := fmt.Sscanf(parts[2], "m=%d,t=%d,p=%d", &params.memory, &params.time, &params.threads); err != nil {
		return params, false
	}
	var err error
	params.salt, err = base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return params, false
	}
	params.key, err = base64.RawStdEncoding.DecodeString(parts[4])
	return params, err == nil
}
