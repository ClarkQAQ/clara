package relay

import (
	"context"
	"errors"
	"slices"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/audit/cloud"
)

func TestChannelChangesPruneModelRoutes(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	actor := audit.Actor{Identity: "admin"}
	other := channel
	other.ID = "other"
	if _, err := s.PutChannel(ctx, actor, other); err != nil {
		t.Fatal(err)
	}
	primary := Candidate{ChannelID: channel.ID, Model: "primary"}
	secondary := Candidate{ChannelID: channel.ID, Model: "secondary"}
	fallback := Candidate{ChannelID: other.ID, Model: "primary"}
	put := func(id string, active int, candidates ...Candidate) Model {
		t.Helper()
		m, err := s.PutModel(ctx, actor, Model{ID: id, APIEnabled: true, InternalEnabled: true,
			Automatic: true, Active: active, Candidates: candidates, Price: &Price{Input: "1", Output: "2"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.cachedModel(ctx, id); err != nil {
			t.Fatal(err)
		}
		return m
	}
	mixed := put("mixed", 1, fallback, primary, secondary)
	only := put("only", 0, secondary)
	untouched := put("untouched", 0, fallback)
	checkCatalogs := func(want ...Model) {
		t.Helper()
		for _, audience := range []catalogAudience{catalogAgent, catalogAPI} {
			models, err := s.cachedModels(ctx, audience)
			if err != nil || len(models) != len(want) {
				t.Fatalf("catalog %d: %+v %v", audience, models, err)
			}
			for i, m := range models {
				if m.ID != want[i].ID || m.Revision != want[i].Revision || !slices.Equal(m.Candidates, want[i].Candidates) {
					t.Fatalf("catalog %d: got %+v, want %+v", audience, m, want[i])
				}
			}
		}
	}
	checkCatalogs(mixed, only, untouched)
	if _, err := s.destination(ctx, primary, "responses"); err != nil {
		t.Fatal(err)
	}
	channel.Models = []string{"secondary"}
	if _, err := s.PutChannel(ctx, actor, channel); err != nil {
		t.Fatal(err)
	}
	got, err := s.cachedModel(ctx, mixed.ID)
	if err != nil || !slices.Equal(got.Candidates, []Candidate{fallback, secondary}) || got.Active != 0 ||
		got.Revision != mixed.Revision+1 || !got.Automatic || !got.APIEnabled || !got.InternalEnabled {
		t.Fatalf("removed active upstream: %+v %v", got, err)
	}
	checkCatalogs(got, only, untouched)
	if _, err := s.destination(ctx, primary, "responses"); !errors.Is(err, ErrRoute) {
		t.Fatalf("in-flight route still reached the removed upstream: %v", err)
	}
	if _, err := s.PutModel(ctx, actor, mixed); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale model edit: %v", err)
	}
	if err := s.DeleteChannel(ctx, actor, channel.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.cachedModel(ctx, mixed.ID)
	if err != nil || !slices.Equal(got.Candidates, []Candidate{fallback}) || got.Revision != mixed.Revision+2 {
		t.Fatalf("surviving channel: %+v %v", got, err)
	}
	checkCatalogs(got, untouched)
	got, err = s.cachedModel(ctx, only.ID)
	if err != nil || len(got.Candidates) != 0 || got.Active != 0 || got.ActiveKeyID != "" || got.APIEnabled || got.InternalEnabled ||
		got.Revision != only.Revision+1 || got.PriceVersion != only.PriceVersion || !equalJSON(got.Price, only.Price) {
		t.Fatalf("model without candidates: %+v %v", got, err)
	}
	got, err = modelConfig(ctx, s.DB.Client, untouched.ID)
	if err != nil || got.Revision != untouched.Revision || !slices.Equal(got.Candidates, untouched.Candidates) {
		t.Fatalf("unrelated model changed: %+v %v", got, err)
	}
}

func TestChannelCleanupRollsBackWithDeletion(t *testing.T) {
	ctx := t.Context()
	s, channel := catalogCacheFixture(t)
	m, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "model", APIEnabled: true,
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}}})
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("channel audit failed")
	s.DB.AuditEntry.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if action, _ := mutation.(*ent.AuditEntryMutation).Action(); action == "model_channel.delete" {
				return nil, failure
			}
			return next.Mutate(ctx, mutation)
		})
	})
	if err := s.DeleteChannel(ctx, audit.Actor{}, channel.ID); !errors.Is(err, failure) {
		t.Fatalf("channel deletion: %v", err)
	}
	if _, err := channelConfig(ctx, s.DB.Client, channel.ID); err != nil {
		t.Fatal(err)
	}
	got, err := modelConfig(ctx, s.DB.Client, m.ID)
	if err != nil || got.Revision != m.Revision || !got.APIEnabled || !slices.Equal(got.Candidates, m.Candidates) {
		t.Fatalf("model changed after rollback: %+v %v", got, err)
	}
}

func TestFailoverCannotRestoreRemovedChannelKey(t *testing.T) {
	ctx := t.Context()
	s := backupRelay(t, 1, "")
	channel, err := s.PutChannel(ctx, audit.Actor{}, Channel{
		Name: "keyed", Endpoint: "https://upstream.test", Enabled: true, Protocols: []string{"responses"}, Models: []string{"upstream"},
		Keys: []Key{{Name: "first", Enabled: true, Secret: new("first")}, {Name: "second", Enabled: true, Secret: new("second")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "model", APIEnabled: true,
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "upstream"}}})
	if err != nil {
		t.Fatal(err)
	}
	targets, err := s.targets(ctx, m)
	if err != nil || len(targets) != 2 {
		t.Fatalf("expected two keys: %+v %v", targets, err)
	}
	channel.Keys = channel.Keys[:1]
	if _, err := s.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	if advanced, err := s.advanceTarget(ctx, m.ID, targets[1], m.Revision); err != nil || advanced {
		t.Fatalf("advanced to a removed key: %v %v", advanced, err)
	}
}
