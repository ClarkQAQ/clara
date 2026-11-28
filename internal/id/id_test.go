package id

import (
	"testing"

	"go.jetify.com/typeid"
)

func TestNewTypeID(t *testing.T) {
	first, second := New("wiki_page"), New("wiki_page")
	if len(first) != len("wiki_page_")+26 || first >= second {
		t.Fatalf("unexpected TypeIDs for sequential creation: %q, %q", first, second)
	}
	assertVersion(t, first, "wiki_page", 7)
}

func TestDerivedTypeID(t *testing.T) {
	key := Derive("file_msg", "message.attachment", "filemsg:legacy")
	const want = "file_msg_6r4gzcb060hjssvs1vyak7f3q5"
	if key != want || Derive("file_msg", "message.attachment", "filemsg:legacy") != want {
		t.Fatalf("derived TypeID = %q, want %q", key, want)
	}
	for _, other := range []string{
		Derive("file_msg", "message.other", "filemsg:legacy"),
		Derive("file_msg", "message.attachment", "filemsg:other"),
		Derive("message", "message.attachment", "filemsg:legacy"),
	} {
		if key[len("file_msg_"):] == other[len(other)-26:] {
			t.Fatalf("derivation reused the UUID across inputs: %q and %q", key, other)
		}
	}
	assertVersion(t, key, "file_msg", 8)
}

func assertVersion(t *testing.T, key, prefix string, version byte) {
	t.Helper()
	parsed, err := typeid.FromString(key)
	if err != nil || parsed.Prefix() != prefix {
		t.Fatalf("parse %q with prefix %q: %v", key, prefix, err)
	}
	uuid := parsed.UUIDBytes()
	if uuid[6]>>4 != version || uuid[8]>>6 != 2 {
		t.Fatalf("UUID version/variant of %q = %x", key, uuid)
	}
}
