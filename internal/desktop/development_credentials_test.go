//go:build desktopdev

package desktop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestDevelopmentCredentials(t *testing.T) {
	const instance = "https://example.test"
	home := t.TempDir()
	credentials := DevelopmentCredentials(home)
	if err := credentials.Save("EXAMPLE.test/", "saved-token"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "development-session.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("credential permissions = %o, want 600", info.Mode().Perm())
	}

	reopened := DevelopmentCredentials(home)
	if err := reopened.Delete("https://other.test"); err != nil {
		t.Fatal(err)
	}
	if token, err := reopened.Load("https://other.test"); err != nil || token != "" {
		t.Fatalf("an unrelated Cloud origin cannot load the saved credential: %v", err)
	}
	if token, err := reopened.Load(instance); err != nil || token != "saved-token" {
		t.Fatalf("could not restore the saved credential: %v", err)
	}
	if err := reopened.Delete(instance); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Delete(instance); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("credential file was not deleted: %v", err)
	}
}
