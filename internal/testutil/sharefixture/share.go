package sharefixture

import (
	"context"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil"
)

func Create(t testing.TB, ctx context.Context, store *blob.Store, owner string, target blob.ShareTarget, role string) blob.ShareLink {
	t.Helper()
	link, err := store.CreateShareLink(ctx, owner, target, blob.ShareLinkOptions{Role: role}, testutil.ShareLinkBox(t))
	if err != nil {
		t.Fatal(err)
	}
	return link
}

func Accept(t testing.TB, ctx context.Context, store *blob.Store, actor string, link blob.ShareLink) {
	t.Helper()
	result, err := store.AcceptShareLink(ctx, actor, link.Token, link.Role)
	if err != nil || result.Status != blob.ShareLinkAlreadyJoined {
		t.Fatalf("accept share link: %+v, %v", result, err)
	}
}

func Join(t testing.TB, ctx context.Context, store *blob.Store, owner, actor string, target blob.ShareTarget, role string) {
	t.Helper()
	Accept(t, ctx, store, actor, Create(t, ctx, store, owner, target, role))
}
