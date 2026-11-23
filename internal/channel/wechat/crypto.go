package wechat

import (
	"crypto/aes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

// The iLink CDN keeps every media file encrypted with AES-128-ECB and PKCS7
// padding. The key travels in one of three encodings, and all three are read
// here, because a chat may send any of them.

// encryptECBType is what a media reference says its bytes were encrypted with:
// the one cipher this protocol uses. A reference that leaves it out is a file
// the client cannot open, so it travels on everything this node uploads.
const encryptECBType = 1

// decodeAESKey reads a key that is either a 32 character hex string, base64 of
// the raw sixteen bytes, or base64 of the hex string.
func decodeAESKey(encoded string) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if isHexKey(encoded) {
		return hex.DecodeString(encoded)
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, fmt.Errorf("ilink: could not decode aes_key: %w", err)
	}
	if len(decoded) == 16 {
		return decoded, nil
	}
	if len(decoded) == 32 && isHexKey(string(decoded)) {
		return hex.DecodeString(string(decoded))
	}
	return nil, fmt.Errorf("ilink: invalid aes_key length: %d", len(decoded))
}

// isHexKey reports whether one string is a 32 character hex key.
func isHexKey(value string) bool {
	if len(value) != 32 {
		return false
	}
	if _, err := hex.DecodeString(value); err != nil {
		return false
	}
	return true
}

// encodeAESKeyHex renders a key the way getuploadurl expects it.
func encodeAESKeyHex(key []byte) string { return hex.EncodeToString(key) }

// encodeAESKeyBase64 renders a key the way CDNMedia.aes_key carries it: base64
// of the hex string, which is what the server hands back on download.
func encodeAESKeyBase64(key []byte) string {
	return base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(key)))
}

// encryptECB encrypts plaintext with AES-128-ECB and PKCS7 padding.
func encryptECB(plaintext, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	padded := padPKCS7(plaintext, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	for offset := 0; offset < len(padded); offset += aes.BlockSize {
		block.Encrypt(ciphertext[offset:offset+aes.BlockSize], padded[offset:offset+aes.BlockSize])
	}
	return ciphertext, nil
}

// decryptECB decrypts AES-128-ECB ciphertext and strips the padding.
func decryptECB(ciphertext, key []byte) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ilink: invalid ciphertext length: %d", len(ciphertext))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, len(ciphertext))
	for offset := 0; offset < len(ciphertext); offset += aes.BlockSize {
		block.Decrypt(plaintext[offset:offset+aes.BlockSize], ciphertext[offset:offset+aes.BlockSize])
	}
	return unpadPKCS7(plaintext)
}

// encryptedSize is how many bytes one raw file takes once encrypted.
func encryptedSize(raw int) int {
	return ((raw + 1 + aes.BlockSize - 1) / aes.BlockSize) * aes.BlockSize
}

func padPKCS7(data []byte, blockSize int) []byte {
	padding := blockSize - len(data)%blockSize
	pad := make([]byte, padding)
	for index := range pad {
		pad[index] = byte(padding)
	}
	return append(data, pad...)
}

func unpadPKCS7(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("ilink: empty ciphertext")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > len(data) || padding > aes.BlockSize {
		return nil, fmt.Errorf("ilink: invalid PKCS7 padding")
	}
	return data[:len(data)-padding], nil
}
