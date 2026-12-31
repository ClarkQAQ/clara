package profiles

import (
	"strings"
	"testing"
)

func TestEffectiveDisplayName(t *testing.T) {
	const id = "account_01hxxxxxxxxxxxxxxx1234abcd"
	key := strings.Repeat("7ac1e029", 8)
	for _, test := range []struct {
		name, email, key, id, want string
	}{
		{"  小林  ", "lin@example.test", key, id, "小林"},
		{" ", "lin@work@example.test", key, id, "lin@work"},
		{"", "", key, id, "7ac1e029"},
		{"", "", "", id, "1234abcd"},
		{"", "", "", "one", "one"},
	} {
		profile := AccountProfile{ID: test.id, DisplayName: test.name, Email: test.email, NostrPubkey: test.key}
		if got := profile.EffectiveDisplayName(); got != test.want {
			t.Errorf("effective name for %+v = %q, want %q", profile, got, test.want)
		}
	}
}
