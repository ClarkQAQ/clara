package blob

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
)

func TestWriteScoped(t *testing.T) {
	ctx := t.Context()
	s, db := testLibrary(t, 8)
	scopePolicies["record"] = func(string) error { return nil }
	defer delete(scopePolicies, "record")
	source, err := StageContent(ctx, strings.NewReader("body"), 8)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if err := s.WriteScoped(ctx, "one", []string{"one"}, func(tx *ent.Tx, b *ScopedWrite) error {
		if _, err := b.For("two", "record"); !errors.Is(err, fs.ErrPermission) {
			t.Fatal(err)
		}
		w, err := b.For("one", Space)
		if err != nil {
			return err
		}
		return w.WriteStaged("/source", source)
	}); err != nil {
		t.Fatal(err)
	}
	abort := errors.New("abort")
	copyFile := func(ctx context.Context, fail bool) error {
		return s.WriteScoped(ctx, "one", []string{"two", "one", "two"}, func(tx *ent.Tx, b *ScopedWrite) error {
			src, err := b.For("one", Space)
			if err != nil {
				return err
			}
			dest, err := b.For("two", "record")
			if err != nil {
				return err
			}
			if err := dest.CloneFrom(src, "/source", "/file"); err != nil {
				return err
			}
			if err := tx.Account.UpdateOneID("two").SetDisplayName("updated").Exec(ctx); err != nil {
				return err
			}
			if fail {
				if err := dest.Write("/new", []byte("lost")); err != nil {
					return err
				}
				return abort
			}
			if err := dest.Write("/big", []byte("12345")); !errors.Is(err, ErrQuota) {
				t.Fatalf("expected quota, got %v", err)
			}
			return src.Remove("/source")
		})
	}
	if err := copyFile(ctx, true); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if db.Account.GetX(ctx, "two").DisplayName == "updated" || db.File.Query().Where(file.NamespaceEQ("record")).ExistX(ctx) || db.Blob.Query().CountX(ctx) != 1 {
		t.Fatal("partial write")
	}
	lost, err := sourceFromBytes(ctx, []byte("lost"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.scanStoredContent(ctx, lost.SHA512, lost.Size, lost.crc); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("orphaned upload: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := copyFile(cancelled, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := copyFile(ctx, false); err != nil {
		t.Fatal(err)
	}
	row := db.File.Query().Where(file.NamespaceEQ("record")).OnlyX(ctx)
	if row.AccountID != "two" || row.CreatorID != "one" || db.Account.GetX(ctx, "two").DisplayName != "updated" {
		t.Fatal("wrong owner, creator or metadata")
	}
	if body, err := s.Scope("record").Read(ctx, "two", "/file"); err != nil || string(body) != "body" {
		t.Fatalf("copy: %q %v", body, err)
	}
}

func TestReverseScopedCopies(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	for _, owner := range []string{"one", "two"} {
		if err := s.Write(ctx, owner, "/source", []byte(owner), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	var group sync.WaitGroup
	for _, pair := range [][2]string{{"one", "two"}, {"two", "one"}} {
		group.Go(func() {
			src, dst := pair[0], pair[1]
			for range 2 {
				err := s.WriteScoped(ctx, src, []string{src, dst}, func(tx *ent.Tx, batch *ScopedWrite) error {
					row, err := tx.Account.Get(ctx, dst)
					if err != nil {
						return err
					}
					if row.DisplayName == "copied" {
						return nil
					}
					a, err := batch.For(src, Space)
					if err != nil {
						return err
					}
					b, err := batch.For(dst, Space)
					if err != nil {
						return err
					}
					if err := b.CloneFrom(a, "/source", "/copy"); err != nil {
						return err
					}
					return tx.Account.UpdateOneID(dst).SetDisplayName("copied").Exec(ctx)
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	group.Wait()
	if db.File.Query().CountX(ctx) != 4 {
		t.Fatal("duplicate files")
	}
	for _, pair := range [][2]string{{"one", "two"}, {"two", "one"}} {
		if data, err := s.Read(ctx, pair[1], "/copy"); err != nil || string(data) != pair[0] {
			t.Fatalf("copy %v: %q, %v", pair, data, err)
		}
	}
}
