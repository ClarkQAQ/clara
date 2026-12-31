package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"clara/internal/apperror"
	"fiatjaf.com/nostr"
)

const nip98Window = 60 * time.Second

var ErrNostrProof = apperror.New("nostr_proof_invalid", "The Nostr HTTP signature is invalid or expired")

type NostrProof struct {
	Pubkey    string
	EventID   string
	ExpiresAt int64
}

func VerifyNIP98(header, requestURL, method string, body []byte, now time.Time) (NostrProof, error) {
	scheme, encoded, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Nostr") || len(encoded) > 16<<10 || requestURL == "" {
		return NostrProof{}, ErrNostrProof
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return NostrProof{}, ErrNostrProof
	}
	var event nostr.Event
	if err := json.Unmarshal(raw, &event); err != nil || event.Kind != nostr.KindHTTPAuth {
		return NostrProof{}, ErrNostrProof
	}
	createdAt := int64(event.CreatedAt)
	if createdAt < now.Add(-nip98Window).Unix() || createdAt > now.Add(nip98Window).Unix() {
		return NostrProof{}, ErrNostrProof
	}
	urlTag, urlOK := nip98Tag(event.Tags, "u")
	methodTag, methodOK := nip98Tag(event.Tags, "method")
	if !urlOK || urlTag != requestURL || !methodOK || methodTag != method {
		return NostrProof{}, ErrNostrProof
	}
	payloadTag, hasPayload := nip98Tag(event.Tags, "payload")
	if len(body) != 0 || hasPayload {
		hash := sha256.Sum256(body)
		if !hasPayload || payloadTag != hex.EncodeToString(hash[:]) {
			return NostrProof{}, ErrNostrProof
		}
	}
	if !event.CheckID() || !event.VerifySignature() {
		return NostrProof{}, ErrNostrProof
	}
	return NostrProof{
		Pubkey: event.PubKey.Hex(), EventID: event.ID.Hex(), ExpiresAt: time.Unix(createdAt, 0).Add(nip98Window + time.Second).UnixMilli(),
	}, nil
}

func nip98Tag(tags nostr.Tags, name string) (string, bool) {
	var value string
	found := false
	for _, tag := range tags {
		if len(tag) == 0 || tag[0] != name {
			continue
		}
		if found || len(tag) != 2 {
			return "", false
		}
		value, found = tag[1], true
	}
	return value, found
}
