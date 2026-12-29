package emoji

import "testing"

func TestCanonical(t *testing.T) {
	for _, example := range []struct{ input, want string }{
		{"🩷", "🩷"},
		{"‼", "‼️"},
		{"✔", "✔️"},
		{"👍🏿", "👍🏿"},
		{"🏳️‍🌈", "🏳️‍🌈"},
		{"🏳‍🌈", "🏳️‍🌈"},
		{"🇨🇳", "🇨🇳"},
		{"👍🔥", ""},
		{"🔥 text", ""},
		{"🏿", ""},
	} {
		value, ok := Canonical(example.input)
		if value != example.want || ok != (example.want != "") {
			t.Errorf("Canonical(%q) = %q, %t, want %q", example.input, value, ok, example.want)
		}
	}
}
