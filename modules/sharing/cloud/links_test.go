package sharing

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/sharing/contract"
	storage "clara/internal/selected/storage/cloud/share"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestScopedTargetClaim(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := t.Context()
			cfg := store.Config{DataRoot: t.TempDir()}
			if dialect == "postgres" {
				cfg.DatabaseURL = postgresfixture.DSN(t)
			}
			db, err := store.Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, id := range []string{"owner", "recipient", "other"} {
				if err := testutil.Account(ctx, db, id, id+"@test.local"); err != nil {
					t.Fatal(err)
				}
			}
			node := db.File.Create().SetNamespace("sample").SetAccountID("owner").SetMode(0600).SetModifiedAt(1).SetPath([]byte("/record")).SaveX(ctx)
			fail := errors.New("grant failed")
			s := New(db, Resources{
				ValidID: func(id string) bool { return id == node.PublicID },
				Active:  func(context.Context, *ent.Client, string) error { return nil },
				Write: func(ctx context.Context, actor string, _ bool, fn func(*ent.Tx) error) error {
					return db.Write(ctx, func(tx *ent.Tx) error {
						if _, err := db.LockAccount(ctx, tx, actor); err != nil {
							return err
						}
						return fn(tx)
					})
				},
				Changed: func(context.Context, *ent.Tx, int64, string, string) error { return nil },
			})
			s.targets = maps.Clone(targets)
			key := ShareTarget{EntryID: node.PublicID}
			opts := ShareLinkOptions{Role: "viewer", MaxAccounts: 1}
			box := testutil.ShareLinkBox(t)
			if _, err := s.CreateShareLink(ctx, "owner", key, opts, box); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("unregistered scope: %v", err)
			}
			reject := true
			s.targets["scope.sample"] = contract.Target{
				IDField: "record_id",
				Resolve: func(ctx context.Context, c *ent.Client, actor, id string) (*ent.File, error) {
					if id != "record" || actor != "owner" {
						return nil, fs.ErrPermission
					}
					return c.File.Get(ctx, node.ID)
				},
				Describe: func(context.Context, *ent.Client, *ent.File) (string, string, string, error) {
					return "Sample", "record", "record", nil
				},
				Access: storage.Access,
				Grant: func(ctx context.Context, tx *ent.Tx, n *ent.File, actor, role string, now int64) error {
					if err := storage.Grant(ctx, tx, n, actor, role, now); err != nil {
						return err
					}
					if reject {
						return fail
					}
					return nil
				},
			}
			if _, err := s.CreateShareLink(ctx, "owner", key, opts, box); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("node bypassed target: %v", err)
			}
			key = ShareTarget{Field: "record_id", ID: "record"}
			link, err := s.CreateShareLink(ctx, "owner", key, opts, box)
			if err != nil {
				t.Fatal(err)
			}
			if view, err := s.PreviewShareLink(ctx, "", link.Token); err != nil || view.Name != "Sample" || view.ID != "" || view.EntryID != "" {
				t.Fatalf("public preview %+v %v", view, err)
			}
			saved := s.targets["scope.sample"]
			delete(s.targets, "scope.sample")
			if view, err := s.PreviewShareLink(ctx, "owner", link.Token); err != nil || view.Status != ShareLinkInvalid {
				t.Fatalf("detached %+v %v", view, err)
			}
			s.targets["scope.sample"] = saved
			check := func(n int) {
				t.Helper()
				if db.StorageGrant.Query().CountX(ctx) != n || db.ShareLinkClaim.Query().CountX(ctx) != n || db.ShareLink.Query().OnlyX(ctx).UsedAccounts != int64(n) {
					t.Fatal("claim, quota and grant diverged")
				}
			}
			if _, err := s.AcceptShareLink(ctx, "recipient", link.Token, opts.Role); !errors.Is(err, fail) {
				t.Fatalf("expected target error: %v", err)
			}
			check(0)
			reject = false
			for range 2 {
				view, err := s.AcceptShareLink(ctx, "recipient", link.Token, opts.Role)
				if err != nil || view.Status != ShareLinkAlreadyJoined || view.Kind != "record" || view.EntryID != "" || view.ID != "record" {
					t.Fatalf("join %+v: %v", view, err)
				}
				check(1)
			}
			if view, err := s.AcceptShareLink(ctx, "other", link.Token, opts.Role); err != nil || view.Status != ShareLinkExhausted {
				t.Fatalf("exhaustion %+v: %v", view, err)
			}
			check(1)
		})
	}
}
