package device

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/composer"
)

// AvailableReferences uses the same routes and active sessions as the workspace prompt.
// No keys are created and no connection is probed.
func (s *Service) AvailableReferences(ctx context.Context, client *ent.Client, account string) ([]composer.Device, error) {
	if s == nil {
		return nil, nil
	}
	var refs []composer.Device
	if s.SSHEnabled() {
		aliases, err := enabledAliases(ctx, client, account)
		if err != nil {
			return nil, err
		}
		for _, alias := range aliases {
			refs = append(refs, composer.Device{Kind: "ssh", ID: alias, Name: alias})
		}
	}
	desktops, err := s.listDesktops(ctx, client, account)
	if err != nil {
		return nil, err
	}
	for _, d := range desktops {
		if d.Enabled && d.Online {
			refs = append(refs, composer.Device{Kind: "desktop", ID: d.ID, Name: d.Name})
		}
	}
	if s.Containers != nil {
		items, err := s.Containers.References(ctx, account)
		if err != nil {
			return nil, err
		}
		refs = append(refs, items...)
	}
	return refs, nil
}

type referenceCursor struct {
	Key  string
	Last composer.Device
}

func compareReferences(a, b composer.Device) int {
	return cmp.Or(
		strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
		strings.Compare(a.Kind, b.Kind),
		strings.Compare(a.ID, b.ID),
	)
}

func (s *Service) SearchReferences(ctx context.Context, account, query, cursor string, limit int) ([]composer.Device, string, error) {
	if limit < 0 {
		return nil, "", ErrInvalid
	}
	if limit == 0 {
		limit = 20
	}
	query = strings.ToLower(strings.TrimSpace(query))
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(account+"\x00"+query)))
	var after referenceCursor
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(raw, &after) != nil || after.Key != key || after.Last.ID == "" {
			return nil, "", ErrInvalid
		}
	}
	if s == nil {
		return nil, "", nil
	}
	refs, err := s.AvailableReferences(ctx, s.DB.Client, account)
	if err != nil {
		return nil, "", err
	}
	refs = slices.DeleteFunc(refs, func(d composer.Device) bool {
		return !strings.Contains(strings.ToLower(d.Name), query) || cursor != "" && compareReferences(d, after.Last) <= 0
	})
	slices.SortFunc(refs, compareReferences)
	if len(refs) <= limit {
		return refs, "", nil
	}
	raw, _ := json.Marshal(referenceCursor{Key: key, Last: refs[limit-1]})
	return refs[:limit], base64.RawURLEncoding.EncodeToString(raw), nil
}
