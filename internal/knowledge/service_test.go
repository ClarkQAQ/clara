package knowledge

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/wikirevision"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"

	"clara/pkg/util/id"
)

func wikiFixture(t *testing.T, databaseURL string, quota int64) *Service {
	t.Helper()
	root := t.TempDir()
	database, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: root, DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	for _, name := range []string{"owner", "editor", "viewer", "other"} {
		if err := testutil.Account(t.Context(), database, name, name+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	billingfixture.Enable(t, database, quota)
	storage, err := blob.New(t.Context(), database, config.Env{DataRoot: root, BlobBackend: "localfs",
		MaxFileBytes: 1 << 20, TrashRetention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return New(database, storage)
}

func TestWikiStorageAndMembership(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseWiki(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseWiki(t, postgresfixture.DSN(t)) })
}

func TestSpaceSharingStatus(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifySpaceSharingStatus(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifySpaceSharingStatus(t, postgresfixture.DSN(t)) })
}

func verifySpaceSharingStatus(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	s := wikiFixture(t, databaseURL, 4096)
	space, err := s.CreateSpace(ctx, "owner", "\u56e2\u961f\u7a7a\u95f4", "")
	if err != nil || space.Shared {
		t.Fatalf("new space = %+v, %v", space, err)
	}
	other, err := s.CreateSpace(ctx, "owner", "\u4e2a\u4eba\u7a7a\u95f4", "")
	if err != nil {
		t.Fatal(err)
	}
	assertSharing := func(actor, wantRole string, wantShared bool) {
		t.Helper()
		list, err := s.ListSpaces(ctx, actor, "")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range list.Spaces {
			if item.ID == space.ID {
				found = true
				if item.Role != wantRole || item.Shared != wantShared {
					t.Fatalf("%s list sharing = %+v", actor, item)
				}
			} else if item.ID != other.ID || item.Shared || actor != "owner" {
				t.Fatalf("%s unexpected space = %+v", actor, item)
			}
		}
		item, err := s.GetSpace(ctx, actor, space.ID)
		if wantRole == "" {
			if found || !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("%s unauthorized sharing = %+v, %v", actor, item, err)
			}
		} else if !found || err != nil || item.Role != wantRole || item.Shared != wantShared {
			t.Fatalf("%s sharing = %+v, %v", actor, item, err)
		}
	}
	assertSharing("owner", RoleOwner, false)
	assertSharing("editor", "", false)
	link := sharefixture.Create(t, ctx, s.Blobs, "owner", blob.ShareTarget{SpaceID: space.ID}, RoleEditor)
	assertSharing("owner", RoleOwner, false)
	assertSharing("editor", "", false)
	sharefixture.Accept(t, ctx, s.Blobs, "editor", link)
	assertSharing("owner", RoleOwner, true)
	assertSharing("editor", RoleEditor, true)
	if err := s.DB.Account.UpdateOneID("editor").SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertSharing("owner", RoleOwner, false)
	if err := s.DB.Account.UpdateOneID("editor").SetDisabled(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMember(ctx, "owner", space.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	assertSharing("owner", RoleOwner, false)
	assertSharing("editor", "", false)
	if preview, err := s.Blobs.PreviewShareLink(ctx, "editor", link.Token); err != nil || preview.Status != blob.ShareLinkMemberRemoved {
		t.Fatalf("removed member invitation = %+v, %v", preview, err)
	}
	if err := s.DeleteSpace(ctx, "owner", space.ID); err != nil {
		t.Fatal(err)
	}
	if preview, err := s.Blobs.PreviewShareLink(ctx, "", link.Token); err != nil || preview.Status != blob.ShareLinkInvalid {
		t.Fatalf("trashed space invitation = %+v, %v", preview, err)
	}
	if err := s.RestoreSpace(ctx, "owner", space.ID); err != nil {
		t.Fatal(err)
	}
	if preview, err := s.Blobs.PreviewShareLink(ctx, "", link.Token); err != nil || preview.Status != blob.ShareLinkActive {
		t.Fatalf("restored space invitation = %+v, %v", preview, err)
	}
}

func exerciseWiki(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 4096)
	space, err := service.CreateSpace(ctx, "owner", "\u90e8\u7f72\u624b\u518c", "\u7ed9\u56e2\u961f\u8bbf\u95ee\u7684\u77e5\u8bc6")
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{
		Title: "\u56de\u6eda\u6b65\u9aa4", Description: "\u56de\u6eda\u5b88\u5219", Markdown: "# \u53d1\u5e03\n\n\u53ca\u65f6\u590d\u6838\u90e8\u7f72\u3002\n", Tags: []string{"\u5b89\u5168", "\u6d41\u7a0b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if editorSpaces, err := service.ListSpaces(ctx, "editor", ""); err != nil || len(editorSpaces.Spaces) != 0 {
		t.Fatalf("editor sees private spaces: %+v, %v", editorSpaces, err)
	}
	if _, err := service.GetPage(ctx, "other", space.ID, created.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("outsider read: %v", err)
	}

	for _, incoming := range []struct{ account, role string }{{"editor", RoleEditor}, {"viewer", RoleViewer}} {
		link := sharefixture.Create(t, ctx, service.Blobs, "owner", blob.ShareTarget{SpaceID: space.ID}, incoming.role)
		if _, err := service.GetPage(ctx, incoming.account, space.ID, created.ID); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("pending invite can read: %v", err)
		}
		preview, err := service.Blobs.PreviewShareLink(ctx, incoming.account, link.Token)
		if err != nil || preview.Status != blob.ShareLinkActive || preview.Name != space.Name || preview.Kind != "space" ||
			preview.Role != incoming.role || preview.SpaceID != "" {
			t.Fatalf("invitation preview = %+v, %v", preview, err)
		}
		sharefixture.Accept(t, ctx, service.Blobs, incoming.account, link)
		spaces, err := service.ListSpaces(ctx, incoming.account, "")
		if err != nil || len(spaces.Spaces) != 1 || spaces.Spaces[0].Role != incoming.role {
			t.Fatalf("shared space list = %+v, %v", spaces, err)
		}
	}
	if _, err := service.CreatePage(ctx, "viewer", space.ID, CreatePageInput{Title: "unable to write"}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer create = %v", err)
	}
	if _, err := service.GetPage(ctx, "viewer", space.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Blobs.CreateShareLink(ctx, "editor", blob.ShareTarget{SpaceID: space.ID}, blob.ShareLinkOptions{Role: RoleViewer}, testutil.ShareLinkBox(t)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("editor invite = %v", err)
	}

	const sourceName = "/draft.txt"
	const sourceBody = "attachment from collaborator"
	if err := service.Blobs.Write(ctx, "editor", sourceName, []byte(sourceBody), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.CopyAttachment(ctx, "editor", space.ID, created.ID, sourceName)
	if err != nil || snapshot.Size != int64(len(sourceBody)) {
		t.Fatalf("attachment snapshot = %+v, %v", snapshot, err)
	}
	// The reference outlives deletion of the editor's original ordinary file.
	if err := service.Blobs.Remove(ctx, "editor", sourceName, false); err != nil {
		t.Fatal(err)
	}
	_, content, err := service.GetAttachment(ctx, "viewer", space.ID, created.ID, snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := service.Blobs.OpenDownload(ctx, content)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if closeErr := reader.Close(); err != nil || closeErr != nil || string(body) != sourceBody {
		t.Fatalf("download = %q, %v, close %v", body, err, closeErr)
	}
	spaceBytes := storageSize(t, service, spaceDocumentPath(space.ID))
	pageBytes := storageSize(t, service, pageDocumentPath(space.ID, created.ID))
	if usage, err := service.Blobs.Usage(ctx, "owner"); err != nil || usage != spaceBytes+pageBytes+int64(len(sourceBody)) {
		t.Fatalf("owner logical usage = %d, %v", usage, err)
	}
	if _, err := service.UploadAttachment(ctx, "editor", space.ID, created.ID, "quota.bin", "", strings.NewReader(strings.Repeat("x", 4500))); !errors.Is(err, blob.ErrQuota) {
		t.Fatalf("shared upload should use owner quota: %v", err)
	}
	assets, err := service.ListAttachments(ctx, "viewer", space.ID, created.ID)
	if err != nil || len(assets) != 1 {
		t.Fatalf("attachments after failed transaction = %+v, %v", assets, err)
	}
	if err := service.RemoveMember(ctx, "owner", space.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.GetAttachment(ctx, "viewer", space.ID, created.ID, snapshot.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("revoked viewer attachment = %v", err)
	}
	search, err := service.Search(ctx, "viewer", []Reference{{SpaceID: space.ID}}, "\u56de\u6eda", "", 20)
	if err != nil && !errors.Is(err, fs.ErrNotExist) || len(search.Hits) != 0 {
		t.Fatalf("revoked viewer search = %+v, %v", search, err)
	}
	if err := service.DeleteSpace(ctx, "owner", space.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GetPage(ctx, "editor", space.ID, created.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("space deleted then editor reads: %v", err)
	}
	if err := service.RestoreSpace(ctx, "owner", space.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.DeletePage(ctx, "editor", space.ID, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.PurgeExpired(ctx, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if usage, err := service.Blobs.Usage(ctx, "owner"); err != nil || usage != spaceBytes {
		t.Fatalf("purged owner usage = %d, %v", usage, err)
	}
	if _, err := service.GetPage(ctx, "owner", space.ID, created.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("purged page = %v", err)
	}
}

func storageSize(t *testing.T, service *Service, name string) int64 {
	t.Helper()
	entry, err := service.Blobs.Scope(blob.Knowledge).Stat(t.Context(), "owner", name)
	if err != nil {
		t.Fatal(err)
	}
	return entry.Size
}

func TestWikiCollaborativeRevisions(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseWikiRevisions(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseWikiRevisions(t, postgresfixture.DSN(t)) })
}

func exerciseWikiRevisions(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 0)
	space, err := service.CreateSpace(ctx, "owner", "Engineering", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Runbook", Markdown: "Original\n"})
	if err != nil {
		t.Fatal(err)
	}
	steps, err := ReplaceEditorMarkdown(ctx, page.Document, "Edited wiki\n")
	if err != nil {
		t.Fatal(err)
	}
	input := ApplyInput{BaseRevision: 0, ClientID: "editor1", OperationID: "step1", Steps: steps}
	result, err := service.Apply(ctx, "owner", space.ID, page.ID, input)
	if err != nil || result.Page.Revision != int64(len(steps)) || !strings.Contains(result.Page.Markdown, "Edited wiki") {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	replay, err := service.Apply(ctx, "owner", space.ID, page.ID, input)
	if err != nil || replay.Batch.ToRevision != result.Batch.ToRevision {
		t.Fatalf("duplicate operation = %+v, %v", replay, err)
	}
	batches, err := service.Changes(ctx, "owner", space.ID, page.ID, 0)
	if err != nil || len(batches) != 1 || batches[0].FromRevision != 0 || batches[0].ClientID != input.ClientID {
		t.Fatalf("replayed batches = %+v, %v", batches, err)
	}
	steps, err = ReplaceEditorMarkdown(ctx, result.Page.Document, "Second edit\n")
	if err != nil {
		t.Fatal(err)
	}
	rolledUp, err := service.Apply(ctx, "owner", space.ID, page.ID, ApplyInput{
		BaseRevision: result.Page.Revision, ClientID: "editor1", OperationID: "step2", Steps: steps,
	})
	if err != nil {
		t.Fatal(err)
	}
	usage, err := service.Blobs.Usage(ctx, "owner")
	if err != nil || usage != storageSize(t, service, spaceDocumentPath(space.ID))+storageSize(t, service, pageDocumentPath(space.ID, page.ID)) {
		t.Fatalf("current wiki files use %d bytes, %v", usage, err)
	}
	historical := path.Join("/", space.ID, page.ID, strconv.FormatInt(result.Page.Revision, 10)+".md")
	if _, err := service.Blobs.Scope(blob.Knowledge).Stat(ctx, "owner", historical); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("historical snapshot still available: %v", err)
	}
	if batches, err := service.Changes(ctx, "owner", space.ID, page.ID, 0); err != nil || len(batches) != 2 {
		t.Fatalf("grouped snapshot lost collaboration batches: %+v, %v", batches, err)
	}

	var edits sync.WaitGroup
	outcomes := make(chan error, 2)
	for _, key := range []string{"agent1", "agent2"} {
		edits.Go(func() {
			_, err := service.SavePage(ctx, "owner", space.ID, page.ID, SavePageInput{
				BaseRevision: rolledUp.Page.Revision, OperationID: key, ClientID: key, Markdown: "Parallel " + key,
			})
			outcomes <- err
		})
	}
	edits.Wait()
	close(outcomes)
	wins, conflicts := 0, 0
	for err := range outcomes {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("concurrent page saves: %d successful, %d conflicts", wins, conflicts)
	}
	revision, found, err := service.PageSaveReceipt(ctx, "owner", space.ID, page.ID, "step1")
	if err != nil || !found || revision != result.Page.Revision {
		t.Fatalf("receipt = %d, %v, %v", revision, found, err)
	}
}

func TestWikiFlatPageListAndCursor(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyWikiFlatPageList(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyWikiFlatPageList(t, postgresfixture.DSN(t)) })
}

func verifyWikiFlatPageList(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 0)
	space, err := service.CreateSpace(ctx, "owner", "Page list", "")
	if err != nil {
		t.Fatal(err)
	}
	root, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Parent"})
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{root.ID: true}
	rows := make([]*ent.WikiPageCreate, 0, 51)
	for range 51 {
		childID := id.New("wiki_page")
		rows = append(rows, service.DB.WikiPage.Create().SetID(childID).SetSpaceID(space.ID).SetParentID(root.ID).
			SetTitle("Former child").SetDescription("").SetTags([]string{}).SetDocument(root.Document).SetCreatedAt(0).SetUpdatedAt(0))
		wanted[childID] = true
	}
	if err := service.DB.WikiPage.CreateBulk(rows...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{})
	if err != nil || len(first.Pages) != 50 || first.NextCursor == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	legacyCursor := encodeCursor(cursorKey("pages", "owner", space.ID, "", "false"), first.Pages[len(first.Pages)-1].ID)
	second, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{Cursor: legacyCursor})
	if err != nil || len(second.Pages) != 2 || second.NextCursor != "" {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	for _, page := range append(first.Pages, second.Pages...) {
		if page.ParentID != "" || !wanted[page.ID] || page.Document != nil {
			t.Fatalf("invalid page summary = %+v", page)
		}
		delete(wanted, page.ID)
	}
	if len(wanted) != 0 {
		t.Fatalf("missing pages: %+v", wanted)
	}
	if _, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{ParentID: root.ID}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("filtered by parent: %v", err)
	}
	if _, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{ParentID: root.ID, Title: "Nested"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("created a nested page: %v", err)
	}
	if _, err := service.UpdatePage(ctx, "owner", space.ID, root.ID, UpdatePageInput{ParentID: second.Pages[0].ID, Title: "Parent"}); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("moved to a nested page: %v", err)
	}
}

func TestWikiCollaborationRetainsReceiptWithoutExpiredSteps(t *testing.T) {
	ctx := t.Context()
	service := wikiFixture(t, "", 0)
	space, err := service.CreateSpace(ctx, "owner", "Replay retention", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: "Page", Markdown: "Body"})
	if err != nil {
		t.Fatal(err)
	}
	steps := make([]json.RawMessage, maxSteps)
	for i := range steps {
		steps[i] = json.RawMessage(`{"stepType":"addMark","from":1,"to":5,"mark":{"type":"strong"}}`)
	}
	first := ApplyInput{ClientID: "client", OperationID: "first", Steps: steps}
	latest, err := service.Apply(ctx, "owner", space.ID, page.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	for latest.Page.Revision < maxCollaborationLookback+maxSteps {
		latest, err = service.Apply(ctx, "owner", space.ID, page.ID, ApplyInput{
			BaseRevision: latest.Page.Revision, ClientID: "client", OperationID: id.New("edit"), Steps: steps,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	stored, err := service.DB.WikiRevision.Query().Where(wikirevision.PageIDEQ(page.ID), wikirevision.OperationIDEQ(first.OperationID)).Only(ctx)
	if err != nil || len(stored.Steps) != 0 || stored.Revision != maxSteps {
		t.Fatalf("expired batch retained payload or lost metadata: %+v, %v", stored, err)
	}
	replay, err := service.Apply(ctx, "owner", space.ID, page.ID, first)
	if err != nil || replay.Page.Revision != latest.Page.Revision || replay.Batch.ToRevision != stored.Revision || len(replay.Batch.Steps) != 0 {
		t.Fatalf("replay of expired steps changed receipt: %+v, %v", replay, err)
	}
	if _, err := service.Changes(ctx, "owner", space.ID, page.ID, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale client did not require a full snapshot: %v", err)
	}
	batches, err := service.Changes(ctx, "owner", space.ID, page.ID, maxSteps)
	if err != nil || len(batches) != maxCollaborationLookback/maxSteps || len(batches[0].Steps) != maxSteps {
		t.Fatalf("valid client could not replay retained steps: %d, %v", len(batches), err)
	}
}

func TestWikiLargeSearchAndEdit(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifyWikiLargeSearchAndEdit(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifyWikiLargeSearchAndEdit(t, postgresfixture.DSN(t)) })
}

func verifyWikiLargeSearchAndEdit(t *testing.T, dsn string) {
	ctx := t.Context()
	service := wikiFixture(t, dsn, 0)
	const query = "甲乙丙丁戊己庚辛壬癸子丑寅卯辰巳午未"
	var scope []Reference
	for i := range 2 {
		space, err := service.CreateSpace(ctx, "owner", "Search "+strconv.Itoa(i), "")
		if err != nil {
			t.Fatal(err)
		}
		page, err := service.CreatePage(ctx, "owner", space.ID, CreatePageInput{Title: query, Markdown: "Body"})
		if err != nil {
			t.Fatal(err)
		}
		for range 26 {
			scope = append(scope, Reference{SpaceID: space.ID, PageID: page.ID})
		}
		if i == 0 {
			scope = append(scope, Reference{SpaceID: space.ID})
		}
	}
	first, err := service.Search(ctx, "owner", scope, query, "", 1)
	if err != nil || len(first.Hits) != 1 || first.NextCursor == "" {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	second, err := service.Search(ctx, "owner", scope, query, first.NextCursor, 1)
	if err != nil || len(second.Hits) != 1 || second.NextCursor != "" || second.Hits[0].Page.ID == first.Hits[0].Page.ID {
		t.Fatalf("second page: %+v, %v", second, err)
	}
	page := first.Hits[0].Page
	steps := make([]json.RawMessage, 101)
	for i := range steps {
		steps[i] = json.RawMessage(`{"stepType":"replace","from":1,"to":1,"slice":{"content":[{"type":"text","text":"x"}]}}`)
	}
	input := ApplyInput{ClientID: "test", OperationID: "101-steps", Steps: steps}
	for range 2 {
		out, err := service.Apply(ctx, "owner", page.SpaceID, page.ID, input)
		if err != nil || out.Page.Revision != 101 || out.Page.Markdown != strings.Repeat("x", 101)+"Body" || len(out.Batch.Steps) != 101 {
			t.Fatalf("101 steps: %+v, %v", out.Page, err)
		}
	}
}
