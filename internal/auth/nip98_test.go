package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func TestVerifyNIP98(t *testing.T) {
	const target = "https://clara.example/api/nostr/login?client=desktop%20app"
	const method = "POST"
	now := time.Unix(1_800_000_000, 0)
	secret := nostr.Generate()
	body := []byte(`{"timezone":"Asia/Shanghai"}`)
	hash := sha256.Sum256(body)
	for _, test := range []struct {
		name     string
		change   func(*nostr.Event)
		tamper   func(*nostr.Event)
		bodyless bool
		valid    bool
	}{
		{name: "standard", valid: true},
		{name: "without request body", bodyless: true, valid: true},
		{name: "kind", change: func(e *nostr.Event) { e.Kind = 1 }},
		{name: "too old", change: func(e *nostr.Event) { e.CreatedAt -= 61 }},
		{name: "in the future", change: func(e *nostr.Event) { e.CreatedAt += 61 }},
		{name: "missing query", change: func(e *nostr.Event) { e.Tags[0][1] = "https://clara.example/api/nostr/login" }},
		{name: "method", change: func(e *nostr.Event) { e.Tags[1][1] = "PUT" }},
		{name: "payload hash", change: func(e *nostr.Event) { e.Tags[2][1] = "other" }},
		{name: "missing payload", change: func(e *nostr.Event) { e.Tags = e.Tags[:2] }},
		{name: "duplicate method", change: func(e *nostr.Event) { e.Tags = append(e.Tags, nostr.Tag{"method", method}) }},
		{name: "tampered ID", tamper: func(e *nostr.Event) { e.ID[0] ^= 1 }},
		{name: "tampered signature", tamper: func(e *nostr.Event) { e.Sig[0] ^= 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := body
			event := nostr.Event{
				CreatedAt: nostr.Timestamp(now.Unix()), Kind: nostr.KindHTTPAuth,
				Tags: nostr.Tags{{"u", target}, {"method", method}, {"payload", hex.EncodeToString(hash[:])}},
			}
			if test.bodyless {
				input, event.Tags = nil, event.Tags[:2]
			}
			if test.change != nil {
				test.change(&event)
			}
			if err := event.Sign(secret); err != nil {
				t.Fatal(err)
			}
			if test.tamper != nil {
				test.tamper(&event)
			}
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			header := "Nostr " + base64.StdEncoding.EncodeToString(data)
			proof, err := VerifyNIP98(header, target, method, input, now)
			if !test.valid {
				if !errors.Is(err, ErrNostrProof) {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil || proof.Pubkey != event.PubKey.Hex() || proof.EventID != event.ID.Hex() || proof.ExpiresAt <= now.UnixMilli() {
				t.Fatalf("proof = %+v, error = %v", proof, err)
			}
		})
	}
}
