package server

import (
	"fmt"
	"testing"

	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/containers/cloud/spec"
	store "clara/internal/store/cloud"
)

func TestContainerAccountBatches(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		s := &Server{Context: Context{Auth: auth.Service{DB: db}}}
		state := spec.NewState()
		state.Containers["empty"] = &spec.Container{}
		state.Containers["one"] = &spec.Container{AccountID: "owner"}
		state.Containers["two"] = &spec.Container{AccountID: "owner"}
		db.Account.Create().SetID("owner").SetEmail("member@example.org").SetPasswordHash("").SetCreatedAt(0).SaveX(ctx)
		for i := range 501 {
			id := fmt.Sprintf("deleted-%d", i)
			state.Containers[id] = &spec.Container{AccountID: id}
		}
		refs, err := s.endpoints().ContainerAccounts(ctx, state)
		if err != nil {
			t.Fatal(err)
		}
		if len(refs) != 502 || refs["owner"].GetLabel() != "member" {
			t.Fatalf("got %d accounts, owner %v", len(refs), refs["owner"])
		}
		for id, ref := range refs {
			if ref.GetId() != id || ref.Deleted != (id != "owner") || ref.LabelIsPlaceholder != ref.Deleted {
				t.Fatalf("unexpected account reference for %q: %v", id, ref)
			}
		}
	})
}
