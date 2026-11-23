package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/testutil"
)

func catalogCacheFixture(t *testing.T) (*Service, Channel) {
	t.Helper()
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	service, err := New(database, auth.Service{DB: database}, config.Env{Model: "env", ModelEndpoint: "https://model.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "fixture", Endpoint: "https://upstream.test", Enabled: true,
		Protocols: []string{"responses"}, Models: []string{"primary", "secondary"}})
	if err != nil {
		t.Fatal(err)
	}
	return service, channel
}

func TestVisibleCatalogCache(t *testing.T) {
	ctx := t.Context()
	service, channel := catalogCacheFixture(t)
	target := Candidate{ChannelID: channel.ID, Model: "primary"}
	agentEntry, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "agent", InternalEnabled: true,
		Candidates: []Candidate{target}, ReasoningLevels: []ReasoningLevel{{Level: "high", DisplayName: "High"}},
		Price: &Price{Input: "1", Output: "2", WeeklySchedule: &WeeklyPriceSchedule{Timezone: "UTC", Rules: []WeeklyPriceRule{
			{Weekdays: []int32{1}, AllDay: true, Input: "2", Output: "3"},
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "api", APIEnabled: true, Candidates: []Candidate{target}}); err != nil {
		t.Fatal(err)
	}
	if err := testutil.Account(ctx, service.DB, "reader", "reader@example.test"); err != nil {
		t.Fatal(err)
	}
	key, _, err := service.Auth.RotateKey(ctx, audit.Actor{Identity: "reader"})
	if err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int32
	service.DB.ManagedModel.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
			queries.Add(1)
			return next.Query(ctx, q)
		})
	}))
	request := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		return out
	}
	assertAPI := func(want ...string) {
		t.Helper()
		out := request(key)
		var body struct{ Data []struct{ ID string } }
		if err := json.Unmarshal(out.Body.Bytes(), &body); err != nil || out.Code != http.StatusOK {
			t.Fatalf("model API: %d %s (%v)", out.Code, out.Body, err)
		}
		var ids []string
		for _, entry := range body.Data {
			ids = append(ids, entry.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("API models: %v, want %v", ids, want)
		}
	}
	assertAPI("api", "env")
	assertAPI("api", "env")
	if out := request(""); out.Code != http.StatusUnauthorized {
		t.Fatalf("cached API directory bypassed authorization: %d", out.Code)
	}
	values, fallback, err := service.Models(ctx)
	if err != nil || len(values) != 2 || values[0].ID != "agent" || values[1].ID != "env" || fallback != "env" {
		t.Fatalf("agent models: %+v, %q (%v)", values, fallback, err)
	}
	values[0].Modalities[0] = "modified"
	values[0].Efforts[0] = "modified"
	values[0].ReasoningLevels[0].DisplayName = "modified"
	values[0].Candidates[0].Model = "modified"
	values[0].Price.Input = "modified"
	values[0].Price.WeeklySchedule.Rules[0].Weekdays[0] = 7
	values[0].Price.WeeklySchedule.Rules[0].Input = "modified"
	values, _, err = service.Models(ctx)
	if err != nil || values[0].Modalities[0] != "text" || values[0].Efforts[0] != "high" || values[0].ReasoningLevels[0].DisplayName != "High" ||
		values[0].Candidates[0].Model != "primary" || values[0].Price.Input != "1" || values[0].Price.WeeklySchedule.Rules[0].Weekdays[0] != 1 ||
		values[0].Price.WeeklySchedule.Rules[0].Input != "2" || queries.Load() != 2 {
		t.Fatalf("cache was altered by a caller or did not retain both audiences: %+v (queries %d, error %v)", values, queries.Load(), err)
	}
	if selected, err := service.SelectModel(ctx, nil, "agent", "high"); err != nil || selected != "agent" || queries.Load() != 2 {
		t.Fatalf("selection missed the agent catalog cache: %q (%v), queries: %d", selected, err, queries.Load())
	}
	language, err := service.AgentModel(ctx, "reader", "agent", "high")
	if err != nil {
		t.Fatal(err)
	}
	_, _, modalities := language.(*agentModel).ModelLimits()
	modalities[0] = "modified"
	if routed, err := service.model(ctx, "agent", true); err != nil || routed.Modalities[0] != "text" {
		t.Fatalf("model limits exposed the cached route: %+v (%v)", routed, err)
	}

	rollback := errors.New("leave the catalog unchanged")
	err = service.writeRouting(ctx, &routingChange{model: agentEntry.ID}, func(tx *ent.Tx) error {
		if err := tx.ManagedModel.DeleteOneID(agentEntry.ID).Exec(ctx); err != nil {
			return err
		}
		if _, err := service.SelectModel(ctx, tx, agentEntry.ID, "high"); !errors.Is(err, ErrModel) {
			return errors.New("selection missed the uncommitted change")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if _, ok := service.routing.catalog.GetIfPresent(catalogAgent); !ok {
		t.Fatal("failed write invalidated the agent catalog")
	}
	if _, ok := service.routing.catalog.GetIfPresent(catalogAPI); !ok {
		t.Fatal("failed write invalidated the API catalog")
	}

	agentEntry.APIEnabled, agentEntry.InternalEnabled = true, false
	if _, err := service.PutModel(ctx, audit.Actor{}, agentEntry); err != nil {
		t.Fatal(err)
	}
	assertAPI("agent", "api", "env")
	values, _, err = service.Models(ctx)
	if err != nil || len(values) != 1 || values[0].ID != "env" {
		t.Fatalf("agent directory remained stale after commit: %+v (%v)", values, err)
	}
	if err := service.DeleteModel(ctx, audit.Actor{}, "api"); err != nil {
		t.Fatal(err)
	}
	assertAPI("agent", "env")
}

func TestVisibleCatalogCacheFillAndRoutingWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service, channel := catalogCacheFixture(t)
	value, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "name", DisplayName: "Before", InternalEnabled: true,
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}, {ChannelID: channel.ID, Model: "secondary"}}})
	if err != nil {
		t.Fatal(err)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	var first atomic.Bool
	service.DB.ManagedModel.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
			value, err := next.Query(ctx, q)
			if first.CompareAndSwap(false, true) {
				close(started)
				select {
				case <-resume:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return value, err
		})
	}))
	read := make(chan error, 1)
	go func() {
		_, _, err := service.Models(ctx)
		read <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if service.routing.mu.TryLock() {
		service.routing.mu.Unlock()
		t.Fatal("catalog fill did not acquire the routing lock")
	}
	written := make(chan error, 1)
	go func() {
		_, err := service.SwitchTarget(ctx, audit.Actor{}, value.ID, 1, "", value.Revision)
		written <- err
	}()
	release()
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	models, _, err := service.Models(ctx)
	if err != nil || len(models) != 2 || models[0].Active != 1 {
		t.Fatalf("routing commit left a stale cached model: %+v (%v)", models, err)
	}
}
