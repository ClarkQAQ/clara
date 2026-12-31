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

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
)

func catalogCacheFixture(t *testing.T) (*Service, Channel) {
	t.Helper()
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	service, err := New(database, auth.Service{DB: database, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}, config.Env{}, nil)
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
	values, defaultAlias, err := service.Models(ctx, "reader")
	if err != nil || len(values) != 0 || defaultAlias != "" {
		t.Fatalf("empty agent catalog: %+v, %q (%v)", values, defaultAlias, err)
	}
	if _, err := service.SelectModel(ctx, nil, "reader", "", ""); !errors.Is(err, ErrModel) {
		t.Fatalf("select from an empty agent catalog: %v", err)
	}
	target := Candidate{ChannelID: channel.ID, Model: "primary"}
	if _, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "shared", InternalEnabled: true, APIEnabled: true, Candidates: []Candidate{target}}); err != nil {
		t.Fatal(err)
	}
	agentEntry, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "agent", InternalEnabled: true,
		Candidates: []Candidate{target}, ReasoningLevels: []ReasoningLevel{{Level: "high", DisplayName: "High"}},
		Price: &Price{Input: "1", Output: "2", WeeklySchedule: &WeeklyPriceSchedule{Timezone: "UTC", Rules: []WeeklyPriceRule{
			{
				Weekdays: []int32{1}, Input: "2", Output: "3",
				TimeRanges: []WeeklyPriceTimeRange{{StartTime: "08:00", EndTime: "10:00"}, {StartTime: "14:00", EndTime: "16:00"}},
			},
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
	assertAPI("api", "shared")
	assertAPI("api", "shared")
	if out := request(""); out.Code != http.StatusUnauthorized {
		t.Fatalf("cached API directory bypassed authorization: %d", out.Code)
	}
	values, defaultAlias, err = service.Models(ctx, "reader")
	if err != nil || len(values) != 2 || values[0].ID != "agent" || values[1].ID != "shared" || defaultAlias != "agent" {
		t.Fatalf("agent models: %+v, %q (%v)", values, defaultAlias, err)
	}
	values[0].Modalities[0] = "modified"
	values[0].Efforts[0] = "modified"
	values[0].ReasoningLevels[0].DisplayName = "modified"
	values[0].Candidates[0].Model = "modified"
	values[0].Price.Input = "modified"
	values[0].Price.WeeklySchedule.Rules[0].Weekdays[0] = 7
	values[0].Price.WeeklySchedule.Rules[0].Input = "modified"
	values[0].Price.WeeklySchedule.Rules[0].TimeRanges[0].StartTime = "modified"
	values, _, err = service.Models(ctx, "reader")
	if err != nil || values[0].Modalities[0] != "text" || values[0].Efforts[0] != "high" || values[0].ReasoningLevels[0].DisplayName != "High" ||
		values[0].Candidates[0].Model != "primary" || values[0].Price.Input != "1" || values[0].Price.WeeklySchedule.Rules[0].Weekdays[0] != 1 ||
		values[0].Price.WeeklySchedule.Rules[0].Input != "2" || values[0].Price.WeeklySchedule.Rules[0].TimeRanges[0].StartTime != "08:00" || queries.Load() != 2 {
		t.Fatalf("cache was altered by a caller or did not retain both audiences: %+v (queries %d, error %v)", values, queries.Load(), err)
	}
	if selected, err := service.SelectModel(ctx, nil, "reader", "", "high"); err != nil || selected != "agent" || queries.Load() != 2 {
		t.Fatalf("selection missed the agent catalog cache: %q (%v), queries: %d", selected, err, queries.Load())
	}
	language, err := service.AgentModel(ctx, "reader", "agent", "high")
	if err != nil {
		t.Fatal(err)
	}
	_, _, modalities := language.(*agentModel).ModelLimits()
	modalities[0] = "modified"
	if routed, err := service.model(ctx, "reader", "agent", true); err != nil || routed.Modalities[0] != "text" {
		t.Fatalf("model limits exposed the cached route: %+v (%v)", routed, err)
	}

	rollback := errors.New("leave the catalog unchanged")
	err = service.writeRouting(ctx, &routingChange{models: []string{agentEntry.ID}}, func(tx *ent.Tx) error {
		if err := tx.ManagedModel.DeleteOneID(agentEntry.ID).Exec(ctx); err != nil {
			return err
		}
		if _, err := service.SelectModel(ctx, tx, "reader", agentEntry.ID, "high"); !errors.Is(err, ErrModel) {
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
	assertAPI("agent", "api", "shared")
	values, defaultAlias, err = service.Models(ctx, "reader")
	if err != nil || len(values) != 1 || values[0].ID != "shared" || defaultAlias != "shared" {
		t.Fatalf("agent directory remained stale after commit: %+v, %q (%v)", values, defaultAlias, err)
	}
	if err := service.DeleteModel(ctx, audit.Actor{}, "api"); err != nil {
		t.Fatal(err)
	}
	assertAPI("agent", "shared")
}

func TestDemoModelCatalog(t *testing.T) {
	ctx := t.Context()
	service, channel := catalogCacheFixture(t)
	service.ModelDemo = true
	if _, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "managed", InternalEnabled: true, APIEnabled: true,
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}}}); err != nil {
		t.Fatal(err)
	}
	values, defaultAlias, err := service.Models(ctx, "reader")
	if err != nil || len(values) != 1 || values[0].ID != "demo" || defaultAlias != "demo" ||
		!slices.Equal(values[0].Efforts, []string{"low", "medium", "high"}) {
		t.Fatalf("demo agent catalog: %+v, %q (%v)", values, defaultAlias, err)
	}
	if selected, err := service.SelectModel(ctx, nil, "reader", "", "medium"); err != nil || selected != "demo" {
		t.Fatalf("demo model selection: %q (%v)", selected, err)
	}
	values, err = service.cachedModels(ctx, catalogAPI)
	if err != nil || len(values) != 1 || values[0].ID != "managed" {
		t.Fatalf("API catalog in demo mode: %+v (%v)", values, err)
	}
	if _, err := service.model(ctx, "reader", "demo", false); !ent.IsNotFound(err) {
		t.Fatalf("demo unexpectedly resolved for the API: %v", err)
	}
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
		_, _, err := service.Models(ctx, "reader")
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
	models, _, err := service.Models(ctx, "reader")
	if err != nil || len(models) != 1 || models[0].ID != value.ID || models[0].Active != 1 {
		t.Fatalf("routing commit left a stale cached model: %+v (%v)", models, err)
	}
}
