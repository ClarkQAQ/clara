package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	authenticatorIssuer = "Clara"
	authenticatorPeriod = 30
	recoveryCodeCount   = 8
)

var mfaEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func authenticatorSeed() (string, error) {
	var data [20]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", err
	}
	return mfaEncoding.EncodeToString(data[:]), nil
}

func provisioningURI(label, seed string) string {
	parameters := url.Values{"issuer": {authenticatorIssuer}, "secret": {seed}}
	uri := url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + authenticatorIssuer + ":" + label,
		RawPath: "/" + url.PathEscape(authenticatorIssuer) + ":" + url.PathEscape(label), RawQuery: parameters.Encode()}
	return uri.String()
}

func authenticatorCode(key []byte, step int64) string {
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(message[:])
	checksum := mac.Sum(nil)
	offset := checksum[len(checksum)-1] & 0x0f
	value := binary.BigEndian.Uint32(checksum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

func verifyAuthenticatorStep(seed, code string, now time.Time, after int64) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	key, err := mfaEncoding.DecodeString(seed)
	if err != nil || len(key) != 20 {
		return 0, false
	}
	step := now.Unix() / authenticatorPeriod
	for _, candidate := range [...]int64{step, step - 1, step + 1} {
		if candidate > after && subtle.ConstantTimeCompare([]byte(code), []byte(authenticatorCode(key, candidate))) == 1 {
			return candidate, true
		}
	}
	return 0, false
}

func newRecoveryCodes() (codes, digests []string, err error) {
	var data [10]byte
	for range recoveryCodeCount {
		if _, err := rand.Read(data[:]); err != nil {
			return nil, nil, err
		}
		code := mfaEncoding.EncodeToString(data[:])
		codes = append(codes, code[:4]+"-"+code[4:8]+"-"+code[8:12]+"-"+code[12:])
		digests = append(digests, digest(code))
	}
	return codes, digests, nil
}

func recoveryCodeIndex(values []string, code string) int {
	if len(code) > 64 {
		return -1
	}
	code = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if len(code) != 16 {
		return -1
	}
	want := digest(code)
	for i, value := range values {
		if subtle.ConstantTimeCompare([]byte(want), []byte(value)) == 1 {
			return i
		}
	}
	return -1
}
