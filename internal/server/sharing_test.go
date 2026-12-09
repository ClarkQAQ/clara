package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func createTestShareLink(t *testing.T, client cloudv1connect.SharingServiceClient, fixture libraryFixture, target *v1.ShareTarget, role string) *v1.ShareLink {
	t.Helper()
	result, err := client.CreateShareLink(t.Context(), wikiRequest(fixture, "one", &v1.CreateShareLinkRequest{
		Target: target, Options: &v1.ShareLinkOptions{Role: role},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return result.Msg
}

func acceptTestShareLink(t *testing.T, client cloudv1connect.SharingServiceClient, fixture libraryFixture, link *v1.ShareLink, actor string) *v1.ShareLinkPreview {
	t.Helper()
	response, err := client.AcceptShareLink(t.Context(), wikiRequest(fixture, actor, &v1.AcceptShareLinkRequest{
		Token: link.Token, ConfirmedRole: link.Role,
	}))
	if err != nil || response.Msg.Status != "already_joined" {
		t.Fatalf("accept share link: %v, %v", response, err)
	}
	return response.Msg
}

func TestShareLinkLifecycle(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		fixture := testLibraryWithStore(t, config.Env{
			DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, SessionTTL: time.Hour,
		}, database)
		if err := database.Account.UpdateOneID("one").SetDisplayName("Share owner").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := testutil.Account(ctx, database, "three", "three@library.test"); err != nil {
			t.Fatal(err)
		}
		token, err := fixture.app.Auth.Issue(ctx, "three")
		if err != nil {
			t.Fatal(err)
		}
		fixture.token["three"] = token
		host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
		t.Cleanup(host.Close)
		base := host.URL + "/api/rpc"
		sharing := cloudv1connect.NewSharingServiceClient(host.Client(), base)
		storage := cloudv1connect.NewAccountStorageServiceClient(host.Client(), base)
		fixture.request(t, "one", http.MethodPut, "/api/files?path=/notes.txt", []byte("notes"), http.StatusNoContent)
		file, err := fixture.app.Blobs.Stat(ctx, "one", "/notes.txt")
		if err != nil {
			t.Fatal(err)
		}
		target := &v1.ShareTarget{EntryId: file.ID}
		invite := createTestShareLink(t, sharing, fixture, target, "viewer")
		if invite.Status != "active" || len(invite.Token) != 43 || invite.ExpiresAt != 0 || invite.MaxAccounts != 0 {
			t.Fatalf("unlimited permanent link: %v", invite)
		}
		preview := func(actor, token string) *v1.ShareLinkPreview {
			t.Helper()
			request := connect.NewRequest(&v1.PreviewShareLinkRequest{Token: token})
			if actor != "" {
				request.Header().Set("Authorization", "Bearer "+fixture.token[actor])
			}
			result, err := sharing.PreviewShareLink(ctx, request)
			if err != nil || result.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("preview: %v, %v", result, err)
			}
			return result.Msg
		}
		if guest := preview("", invite.Token); guest.Status != "active" || guest.Name != "notes.txt" || guest.Kind != "file" ||
			guest.OwnerName != "Share owner" || guest.Role != "viewer" || guest.EntryId != "" || guest.SpaceId != "" {
			t.Fatalf("guest preview: %v", guest)
		}
		if _, err := sharing.AcceptShareLink(ctx, connect.NewRequest(&v1.AcceptShareLinkRequest{Token: invite.Token, ConfirmedRole: "viewer"})); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("guest accepted invite: %v", err)
		}
		if _, err := sharing.ListShareLinks(ctx, wikiRequest(fixture, "two", target)); err == nil {
			t.Fatal("recipient listed owner invitation links")
		}
		updated, err := sharing.UpdateShareLink(ctx, wikiRequest(fixture, "one", &v1.UpdateShareLinkRequest{
			Target: target, LinkId: invite.Id, Options: &v1.ShareLinkOptions{Role: "editor", MaxAccounts: 1},
		}))
		if err != nil || updated.Msg.Token != invite.Token {
			t.Fatalf("updated invitation token: %v, %v", updated, err)
		}
		stale, err := sharing.AcceptShareLink(ctx, wikiRequest(fixture, "two", &v1.AcceptShareLinkRequest{
			Token: invite.Token, ConfirmedRole: "viewer",
		}))
		if err != nil || stale.Msg.Status != "role_changed" || stale.Msg.Role != "editor" {
			t.Fatalf("stale acceptance: %v, %v", stale, err)
		}
		invite = updated.Msg
		type claim struct {
			actor  string
			status string
			err    error
		}
		claims := make(chan claim, 2)
		for _, actor := range []string{"two", "three"} {
			go func() {
				result, err := sharing.AcceptShareLink(ctx, wikiRequest(fixture, actor, &v1.AcceptShareLinkRequest{Token: invite.Token, ConfirmedRole: invite.Role}))
				if err != nil {
					claims <- claim{actor: actor, err: err}
					return
				}
				claims <- claim{actor: actor, status: result.Msg.Status}
			}()
		}
		var winner, rejected string
		for range 2 {
			result := <-claims
			switch {
			case result.err != nil:
				t.Fatal(result.err)
			case result.status == "already_joined":
				winner = result.actor
			case result.status == "exhausted":
				rejected = result.actor
			default:
				t.Fatalf("unexpected claim status: %+v", result)
			}
		}
		if winner == "" || rejected == "" {
			t.Fatalf("share quota did not allow exactly one account: %q / %q", winner, rejected)
		}
		if retry := acceptTestShareLink(t, sharing, fixture, invite, winner); retry.EntryId != file.ID || retry.Role != "editor" {
			t.Fatalf("retry lost destination or role: %v", retry)
		}
		listed, err := sharing.ListShareLinks(ctx, wikiRequest(fixture, "one", target))
		if err != nil || len(listed.Msg.Links) != 1 || listed.Msg.Links[0].UsedAccounts != 1 {
			t.Fatalf("retry consumed another seat: %v, %v", listed, err)
		}
		oldLink := createTestShareLink(t, sharing, fixture, target, "viewer")
		if _, err := storage.RemoveStorageMember(ctx, wikiRequest(fixture, "one", &v1.StorageMemberKey{
			EntryId: file.ID, AccountId: winner,
		})); err != nil {
			t.Fatal(err)
		}
		if removed := preview(winner, oldLink.Token); removed.Status != "member_removed" {
			t.Fatalf("link created before removal stayed valid for removed member: %v", removed)
		}
		acceptTestShareLink(t, sharing, fixture, oldLink, rejected)
		newLink := createTestShareLink(t, sharing, fixture, target, "viewer")
		acceptTestShareLink(t, sharing, fixture, newLink, winner)
		if _, err := sharing.RevokeShareLink(ctx, wikiRequest(fixture, "one", &v1.ShareLinkKey{
			Target: target, LinkId: newLink.Id,
		})); err != nil {
			t.Fatal(err)
		}
		if revoked := preview("", newLink.Token); revoked.Status != "revoked" || revoked.Name != "" {
			t.Fatalf("revoked link: %v", revoked)
		}
		fixture.request(t, winner, http.MethodGet, "/api/storage/shared/"+file.ID, nil, http.StatusOK)
	})
}
