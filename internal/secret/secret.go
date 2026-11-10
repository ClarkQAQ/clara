package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
)

var ErrUnavailable = errors.New("deployment credential encryption is not configured")

type Box struct{ cipher.AEAD }

func New(encoded string) (*Box, error) {
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("SECRETS_CONFIG_KEY must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	value, err := cipher.NewGCM(block)
	return &Box{value}, err
}

func (b *Box) SealText(scope, text string) ([]byte, error) {
	if b == nil {
		return nil, ErrUnavailable
	}
	nonce := make([]byte, b.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.Seal(nonce, nonce, []byte(text), []byte(scope)), nil
}

func (b *Box) OpenText(scope string, value []byte) (string, error) {
	if b == nil {
		return "", ErrUnavailable
	}
	n := b.NonceSize()
	if len(value) < n {
		return "", errors.New("encrypted credential is incomplete")
	}
	data, err := b.Open(nil, value[:n], value[n:], []byte(scope))
	return string(data), err
}
