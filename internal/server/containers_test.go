package server_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"clara/ent/cloud/auditentry"
	"clara/internal/apipath"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/containers/cloud"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/server"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
)

func TestContainerRPCPermissionsAndTransfers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 8 << 20, TrashRetention: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}
	db, err := testutil.Open(ctx, cfg.DataRoot)
	check(err)
	t.Cleanup(func() { _ = db.Close() })
	billingfixture.Enable(t, db, cfg.MaxFileBytes)
	blobs, err := blob.New(ctx, db, cfg)
	check(err)
	t.Cleanup(blobs.Close)
	containers, err := container.New(t.Context(), db, blobs, t.TempDir())
	check(err)
	t.Cleanup(containers.Close)
	app := &server.Server{Context: server.Context{Auth: auth.Service{DB: db, Config: cfg}, Blobs: blobs, Containers: containers, Devices: &device.Service{DB: db, Containers: containers}, Log: slog.New(slog.DiscardHandler)}}
	site := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(site.Close)
	rpc := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+apipath.Prefix+"/rpc")
	type caller struct {
		token string
		admin bool
	}
	issue := func(id string, admin bool) caller {
		t.Helper()
		check(db.Account.Create().SetID(id).SetEmail(id + "@containers.test").SetAdmin(admin).SetPasswordHash("").SetCreatedAt(0).Exec(ctx))
		token, err := app.Auth.Issue(ctx, id)
		check(err)
		return caller{token, admin}
	}
	admin, owner, other := issue("admin", true), issue("owner", false), issue("other", false)
	check(db.Account.UpdateOneID("owner").SetDisplayName("Workspace owner").Exec(ctx))
	unauthorized := caller{token: owner.token, admin: true}
	action := func(actor caller, op, id string, value any, want ...connect.Code) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		check(err)
		req := connect.NewRequest(&v1.ContainerActionRequest{Action: op, Id: id, BodyJson: string(raw), Admin: actor.admin})
		if actor.token != "" {
			req.Header().Set("Authorization", "Bearer "+actor.token)
		}
		res, err := rpc.ContainerAction(ctx, req)
		if len(want) > 0 {
			if connect.CodeOf(err) != want[0] {
				t.Fatalf("%s: got %v, want %v", op, err, want[0])
			}
			return nil
		}
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		if actor.admin && op == "list" {
			ref := res.Msg.Accounts["owner"]
			if len(res.Msg.Accounts) != 1 || ref.GetId() != "owner" || ref.GetLabel() != "Workspace owner" || ref.GetDeleted() {
				t.Fatalf("container owner references: %v", res.Msg.Accounts)
			}
		} else if len(res.Msg.Accounts) != 0 {
			t.Fatalf("unexpected owner references for %s: %v", op, res.Msg.Accounts)
		}
		return []byte(res.Msg.ResultJson)
	}
	transfer := func(actor caller, op, id, path string, data []byte, want int) []byte {
		t.Helper()
		query := url.Values{"action": {op}, "id": {id}, "path": {path}, "admin": {strconv.FormatBool(actor.admin)}}
		method := http.MethodGet
		if data != nil {
			method = http.MethodPost
		}
		if op == "loadImage" {
			query.Set("name", "test")
			query.Set("platform", "linux/arm64")
		}
		req, err := http.NewRequestWithContext(ctx, method, site.URL+apipath.Prefix+"/containers/transfer?"+query.Encode(), bytes.NewReader(data))
		check(err)
		if actor.token != "" {
			req.Header.Set("Authorization", "Bearer "+actor.token)
		}
		resp, err := site.Client().Do(req)
		check(err)
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		check(err)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d: %q", op, path, resp.StatusCode, want, out)
		}
		return out
	}
	list := func(actor caller) spec.State {
		t.Helper()
		var state spec.State
		check(json.Unmarshal(action(actor, "list", "", nil), &state))
		return state
	}
	action(caller{}, "list", "", nil, connect.CodeUnauthenticated)
	action(unauthorized, "list", "", nil, connect.CodePermissionDenied)
	transfer(caller{}, "download", "unknown", "/hello", nil, http.StatusUnauthorized)
	transfer(unauthorized, "loadImage", "", "", []byte("no"), http.StatusForbidden)
	transfer(owner, "loadImage", "", "", []byte("no"), http.StatusForbidden)

	var archive bytes.Buffer
	image := tar.NewWriter(&archive)
	check(image.WriteHeader(&tar.Header{Name: "hello", Mode: 0644, Size: 4}))
	_, err = image.Write([]byte("base"))
	check(err)
	check(image.Close())
	var img spec.Image
	check(json.Unmarshal(transfer(admin, "loadImage", "", "", archive.Bytes(), http.StatusOK), &img))
	policy := spec.Policy{CPUs: 1, MemoryMiB: 256, DiskMiB: 512, ImageID: img.ID, NodeID: "builtin", Offline: true, Script: "private-setting"}
	var created struct{ ID string }
	check(json.Unmarshal(action(admin, "create", "", spec.Container{AccountID: "owner", Name: "Workspace", RetentionDays: 7, Policy: policy}), &created))
	id := created.ID
	await := func(grant, status string) *spec.Container {
		t.Helper()
		for {
			c := list(admin).Containers[id]
			if c == nil || c.Error != "" {
				t.Fatalf("workspace not available: %+v", c)
			}
			if c.Grant == grant && c.Status == status {
				return c
			}
			select {
			case <-ctx.Done():
				t.Fatalf("waiting for %s/%s: %+v", grant, status, c)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	if c := await("active", "stopped"); c.Policy.Script != policy.Script || c.AccountID != "owner" {
		t.Fatal("admin assignment mismatch")
	}
	self := list(owner)
	if len(self.Containers) != 1 || self.Containers[id] == nil || self.Containers[id].Policy.Script != "" || self.Containers[id].Applied.Script != "" || len(self.Nodes) != 0 || len(list(other).Containers) != 0 {
		t.Fatal("container list exposed another account or private settings")
	}
	for _, op := range []string{"delete", "update", "migrate", "reimage", "volume", "create"} {
		action(owner, op, id, nil, connect.CodePermissionDenied)
	}
	action(other, "stop", id, nil, connect.CodeNotFound)
	action(other, "files", id, map[string]string{"path": "/"}, connect.CodeNotFound)
	transfer(other, "download", id, "/hello", nil, http.StatusNotFound)
	transfer(other, "upload", id, "/x", []byte("forbidden"), http.StatusNotFound)
	if data := transfer(owner, "download", id, "/hello", nil, http.StatusOK); string(data) != "base" || list(owner).Containers[id].Status != "stopped" {
		t.Fatal("offline download changed container state")
	}
	payload := []byte("file\x00payload")
	transfer(admin, "upload", id, "/report", payload, http.StatusOK)
	await("active", "running")
	if data := transfer(owner, "download", id, "/report", nil, http.StatusOK); !bytes.Equal(data, payload) {
		t.Fatal("admin upload did not reach owner")
	}
	transfer(owner, "upload", id, "/report", []byte("collision"), http.StatusConflict)
	action(admin, "files", id, map[string]string{"path": "/"})
	action(admin, "terminal", id, map[string]string{"op": "close", "window": "closed"})
	root := "container://" + id + "/"
	export := map[string]string{"from": root + "report", "to": "local:///mnt/copied"}
	action(other, "copy", id, export, connect.CodeNotFound)
	action(owner, "copy", id, map[string]string{"from": "local:///mnt/a", "to": "local:///mnt/b"}, connect.CodeInvalidArgument)
	action(admin, "copy", id, export)
	if data, err := blobs.Read(ctx, "owner", "/copied"); err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("cross-end copy: %q %v", data, err)
	}
	if _, err := blobs.Read(ctx, "admin", "/copied"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("admin copy selected wrong account: %v", err)
	}
	action(owner, "copy", id, map[string]string{"from": root + "hello", "to": export["to"]}, connect.CodeAlreadyExists)
	transfer(owner, "upload", id, "/returned", []byte("old"), http.StatusOK)
	move := map[string]any{"from": export["to"], "to": root + "returned"}
	action(owner, "move", id, move, connect.CodeAlreadyExists)
	if data := transfer(owner, "download", id, "/returned", nil, http.StatusOK); string(data) != "old" {
		t.Fatal("rejected move modified the destination")
	}
	move["overwrite"] = true
	action(owner, "move", id, move)
	if _, err := blobs.Read(ctx, "owner", "/copied"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("move kept the original: %v", err)
	}
	if data := transfer(admin, "download", id, "/returned", nil, http.StatusOK); !bytes.Equal(data, payload) {
		t.Fatal("move lost content")
	}

	action(owner, "stop", id, nil)
	stopped := await("active", "stopped")
	transfer(owner, "upload", id, "/blocked", payload, http.StatusConflict)
	action(owner, "move", id, export, connect.CodeFailedPrecondition)
	if _, err := blobs.Read(ctx, "owner", "/copied"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("rejected move wrote destination")
	}
	stopped.ValidUntil = time.Now().Add(-time.Second).UnixMilli()
	action(admin, "update", id, stopped)
	await("retained", "stopped")
	action(owner, "start", id, nil, connect.CodeFailedPrecondition)
	action(owner, "copy", id, export)
	transfer(owner, "upload", id, "/blocked", payload, http.StatusConflict)
	if data := transfer(owner, "download", id, "/report", nil, http.StatusOK); !bytes.Equal(data, payload) {
		t.Fatal("read-only copy modified original")
	}

	rows, err := db.AuditEntry.Query().Where(auditentry.TargetIDEQ(id), auditentry.ActionHasPrefix("container.")).All(ctx)
	check(err)
	audited := map[string]int{}
	for _, row := range rows {
		if row.ActorID != "admin" || row.IdentityID != "admin" {
			t.Fatalf("wrong management actor for %s: %s/%s", row.Action, row.ActorID, row.IdentityID)
		}
		audited[row.Action]++
	}
	for _, op := range []string{"files", "terminal.close", "copy", "upload", "download", "update"} {
		if audited["container."+op] != 1 {
			t.Fatalf("missing or duplicate audit for %s: %v", op, audited)
		}
	}
}
