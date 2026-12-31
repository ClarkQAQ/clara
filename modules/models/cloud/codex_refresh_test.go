package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil/postgresfixture"
)

func codexRoutingFixture(t *testing.T, s *Service) Candidate {
	t.Helper()
	candidate := Candidate{ChannelID: "subscription", Model: "coding", KeyID: "primary"}
	grant := CodexAuthorization{AccountID: "workspace", Access: "old-access", Refresh: "old-refresh", ExpiresAt: time.Now().Add(-time.Hour).UnixMilli()}
	channel := BackupChannel{ID: candidate.ChannelID, Name: "Codex", Kind: ChannelKindCodex, Enabled: true, Models: []string{candidate.Model},
		Keys: []BackupKey{{ID: candidate.KeyID, Enabled: true, Name: "Primary", Codex: &grant}}}
	if err := applyRouting(t, s, []BackupChannel{channel}, nil, false, "USD"); err != nil {
		t.Fatal(err)
	}
	return candidate
}

func TestCodexBackupRefresh(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testCodexBackupRefresh(t, "", "") })
	t.Run("Postgres", func(t *testing.T) { testCodexBackupRefresh(t, postgresfixture.DSN(t), postgresfixture.DSN(t)) })
}

func testCodexBackupRefresh(t *testing.T, sourceDSN, targetDSN string) {
	ctx := t.Context()
	source, target := backupRelayDB(t, 1, "USD", sourceDSN), backupRelayDB(t, 2, "USD", targetDSN)
	candidate := codexRoutingFixture(t, source)
	alias := Model{ID: "assistant", APIEnabled: true, InternalEnabled: true, Candidates: []Candidate{candidate}}
	if _, err := source.PutModel(ctx, audit.Actor{}, alias); err != nil {
		t.Fatal(err)
	}
	channels, models := exportRouting(t, source, true, true)
	data, err := json.Marshal(channels)
	if err != nil || !bytes.Contains(data, []byte(`"refresh_token":"old-refresh"`)) || bytes.Contains(data, []byte(`"secret"`)) {
		t.Fatalf("backup JSON: %s %v", data, err)
	}
	channels = nil
	if err := json.Unmarshal(data, &channels); err != nil {
		t.Fatal(err)
	}
	var refreshes atomic.Int32
	mockCodexIssuer(t, target, func(w http.ResponseWriter, r *http.Request) {
		n := refreshes.Add(1)
		if r.URL.Path != "/oauth/token" || r.FormValue("grant_type") != "refresh_token" ||
			n == 1 && r.FormValue("refresh_token") != "old-refresh" || n == 2 && r.FormValue("refresh_token") != "rotation-1" {
			t.Error("invalid refresh request")
		}
		writeCodexToken(w, "workspace", fmt.Sprintf("rotation-%d", n))
	})
	if err := applyRouting(t, target, channels, models, false, "USD"); err != nil {
		t.Fatal(err)
	}
	preview := planRouting(t, target, channels, models, true, "USD")
	if len(preview.Issues) > 0 || preview.ChannelSkipped != 1 || preview.ModelSkipped != 1 || refreshes.Load() != 0 {
		t.Fatalf("preview: %+v, refreshes %d", preview, refreshes.Load())
	}
	before, _ := source.DB.ModelChannel.Get(ctx, candidate.ChannelID)
	after, _ := target.DB.ModelChannel.Get(ctx, candidate.ChannelID)
	if bytes.Equal(before.Credentials, after.Credentials) {
		t.Fatal("backup ciphertext reused")
	}
	selected, err := target.Managed(ctx)
	if err != nil || len(selected) != 1 || selected[0].ActiveKeyID != candidate.KeyID || !slices.Equal(selected[0].Candidates, alias.Candidates) {
		t.Fatalf("imported targets: %+v %v", selected, err)
	}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			grant, err := target.resolveCodex(ctx, candidate, "")
			if err != nil || grant.AccountID != "workspace" || grant.Refresh != "rotation-1" {
				t.Errorf("refresh: %+v %v", grant, err)
			}
		})
	}
	group.Wait()
	fresh, err := target.resolveCodex(ctx, candidate, "old-access")
	if err != nil || fresh.Refresh != "rotation-1" || refreshes.Load() != 1 {
		t.Fatalf("stale rejection: %+v %v", fresh, err)
	}
	next, err := target.resolveCodex(ctx, candidate, fresh.Access)
	if err != nil || next.Refresh != "rotation-2" || refreshes.Load() != 2 {
		t.Fatalf("forced refresh: %+v %v", next, err)
	}
	changed := planRouting(t, target, channels, models, true, "USD")
	if changed.ChannelUpdated != 1 || changed.Fingerprint == preview.Fingerprint {
		t.Fatalf("preview did not observe rotation: %+v", changed)
	}
	values, _ := exportRouting(t, target, true, false)
	if got := values[0].Keys[0]; got.Codex == nil || *got.Codex != next || got.ID != candidate.KeyID || got.Name != "Primary" {
		t.Fatalf("rotated backup: %+v", got)
	}
}

func TestCodexReauthorizationAndTransientErrors(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	ctx := t.Context()
	candidate := codexRoutingFixture(t, s)
	var calls atomic.Int32
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503)
		case 2:
			http.Error(w, `{"error":{"code":"refresh_token_reused"}}`, http.StatusUnauthorized)
		case 3:
			if r.FormValue("code") != "reauthorize" {
				t.Error("unexpected authentication")
			}
			writeCodexToken(w, "other-account", "another-refresh")
		default:
			t.Error("unexpected refresh")
		}
	})
	if _, err := s.resolveCodex(ctx, candidate, ""); !errors.Is(err, ErrCodexLoginFailed) {
		t.Fatalf("transient failure: %v", err)
	}
	if _, err := s.resolveCodex(ctx, candidate, ""); !errors.Is(err, ErrCodexReauthRequired) {
		t.Fatalf("revoked token: %v", err)
	}
	channel, err := channelConfig(ctx, s.DB.Client, candidate.ChannelID)
	if err != nil || !channel.Keys[0].ReauthRequired || len(enabledKeys(channel, "")) != 0 {
		t.Fatalf("missing authorization status: %+v %v", channel, err)
	}
	if _, err := s.resolveCodex(ctx, candidate, ""); err == nil || calls.Load() != 2 {
		t.Fatalf("invalid token reused: %v", err)
	}
	reauthorizeFixture(t, s, channel)
	grant, err := s.resolveCodex(ctx, candidate, "")
	if err != nil || grant.AccountID != "other-account" || grant.Refresh != "another-refresh" || calls.Load() != 3 {
		t.Fatalf("rebind: %+v %v", grant, err)
	}
}

func reauthorizeFixture(t *testing.T, s *Service, channel Channel) {
	t.Helper()
	ctx := t.Context()
	login, err := s.StartCodexLogin(ctx, "admin", "browser")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, "reauthorize"); err != nil {
		t.Fatal(err)
	}
	channel.Keys[0].OAuthDraft = login.DraftID
	value, err := s.PutChannel(ctx, audit.Actor{Identity: "admin"}, channel)
	if err != nil || value.Keys[0].ID != channel.Keys[0].ID || value.Keys[0].ReauthRequired {
		t.Fatalf("reauthorization: %+v %v", value, err)
	}
}

func TestCodexRefreshCannotOverwriteReplacements(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testCodexRefreshReplacements(t, func(testing.TB) string { return "" }) })
	t.Run("Postgres", func(t *testing.T) { testCodexRefreshReplacements(t, postgresfixture.DSN) })
}

func testCodexRefreshReplacements(t *testing.T, dsn func(testing.TB) string) {
	for _, change := range []string{"delete", "import", "login"} {
		t.Run(change, func(t *testing.T) {
			s := backupRelayDB(t, 1, "USD", dsn(t))
			ctx := t.Context()
			candidate := codexRoutingFixture(t, s)
			started, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
				if r.FormValue("grant_type") == "authorization_code" {
					writeCodexToken(w, "replacement", "new-refresh")
					return
				}
				close(started)
				<-resume
				writeCodexToken(w, "workspace", "stale-refresh")
			})
			results := make(chan error, 1)
			go func() {
				_, err := s.resolveCodex(ctx, candidate, "")
				results <- err
			}()
			select {
			case <-started:
			case err := <-results:
				t.Fatalf("refresh stopped early: %v", err)
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := s.resolveCodex(canceled, candidate, ""); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled waiter: %v", err)
			}
			switch change {
			case "delete":
				if err := s.DeleteChannel(ctx, audit.Actor{}, candidate.ChannelID); err != nil {
					t.Fatal(err)
				}
			case "import":
				channels, _ := exportRouting(t, s, true, false)
				channels[0].Keys[0].Codex.Refresh = "new-refresh"
				if err := applyRouting(t, s, channels, nil, true, "USD"); err != nil {
					t.Fatal(err)
				}
			case "login":
				channel, err := channelConfig(ctx, s.DB.Client, candidate.ChannelID)
				if err != nil {
					t.Fatal(err)
				}
				reauthorizeFixture(t, s, channel)
			}
			release()
			if err := <-results; err == nil {
				t.Fatal("used a stale authorization")
			}
			_, saved, err := s.channel(ctx, s.DB.Client, candidate.ChannelID)
			if change == "delete" {
				if !ent.IsNotFound(err) {
					t.Fatalf("deleted channel reappeared: %v", err)
				}
			} else if err != nil || saved.Codex[candidate.KeyID].Refresh != "new-refresh" {
				t.Fatalf("authorization overwritten: %v", err)
			}
		})
	}
}

func TestCodexAuthorizationSelection(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testCodexAuthorizationSelection(t, "") })
	t.Run("Postgres", func(t *testing.T) { testCodexAuthorizationSelection(t, postgresfixture.DSN(t)) })
}

func testCodexAuthorizationSelection(t *testing.T, dsn string) {
	ctx := t.Context()
	s := backupRelayDB(t, 1, "USD", dsn)
	candidate := codexRoutingFixture(t, s)
	channels, _ := exportRouting(t, s, true, false)
	grant := *channels[0].Keys[0].Codex
	grant.AccountID, grant.Access, grant.Refresh = "second", "new-access", "new-refresh"
	grant.ExpiresAt = time.Now().Add(time.Hour).UnixMilli()
	channels[0].Keys = append(channels[0].Keys, BackupKey{ID: "second", Name: "Second", Enabled: true, Codex: &grant})
	if err := applyRouting(t, s, channels, nil, true, "USD"); err != nil {
		t.Fatal(err)
	}
	all := Candidate{ChannelID: candidate.ChannelID, Model: candidate.Model}
	model, err := s.PutModel(ctx, audit.Actor{}, Model{
		ID: "assistant", APIEnabled: true, InternalEnabled: true, Candidates: []Candidate{all, candidate}, Automatic: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	selected, err := s.SwitchTarget(ctx, audit.Actor{}, model.ID, 0, "second", model.Revision)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := s.targets(ctx, selected)
	if err != nil || len(targets) != 2 || targets[0].KeyID != "second" || targets[1].Candidate != candidate {
		t.Fatalf("selection: %+v %v", targets, err)
	}
	if got, err := s.resolveCodex(ctx, targets[0].Candidate, ""); err != nil || got != grant {
		t.Fatalf("selected credential: %+v %v", got, err)
	}
	channel, err := channelConfig(ctx, s.DB.Client, candidate.ChannelID)
	if err != nil {
		t.Fatal(err)
	}
	channel.Keys[1].Enabled = false
	if _, err := s.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	targets, err = s.targets(ctx, selected)
	if err != nil || len(targets) != 1 || targets[0].Candidate != candidate {
		t.Fatalf("disabled selection: %+v %v", targets, err)
	}
	options, total, err := s.RoutingOptions(ctx, "admin", "keys", candidate.ChannelID, "", 10, 0, nil)
	if err != nil || total != 2 || options[0].LabelKind != "all_enabled_keys" || options[1].Value != candidate.KeyID {
		t.Fatalf("routing options: %+v %v", options, err)
	}
	channels, models := exportRouting(t, s, true, true)
	if channels[0].Keys[1].Enabled || *channels[0].Keys[1].Codex != grant || models[0].ActiveKeyID != "second" {
		t.Fatal("backup lost a disabled authorization or the active selection")
	}
	channels[0].Keys[1].Codex = nil
	if plan := planRouting(t, s, channels, nil, true, "USD"); len(plan.Issues) != 1 || !plan.Issues[0].Blocking {
		t.Fatal("accepted an incomplete Codex authorization")
	}
}

func TestCodexRefreshSurvivesFirstRequestCancellation(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	candidate := codexRoutingFixture(t, s)
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-resume
		writeCodexToken(w, "workspace", "new-refresh")
	})
	resolve := func(ctx context.Context) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, err := s.resolveCodex(ctx, candidate, "")
			result <- err
		}()
		return result
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := resolve(ctx)
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("first request stopped early: %v", err)
	}
	second := resolve(t.Context())
	for joined := false; !joined; {
		s.codex.mu.Lock()
		for _, call := range s.codex.refreshes {
			joined = call.waiters == 2
		}
		s.codex.mu.Unlock()
		if !joined {
			select {
			case err := <-second:
				t.Fatalf("second request stopped early: %v", err)
			case <-time.After(time.Millisecond):
			}
		}
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first request: %v", err)
	}
	release()
	if err := <-second; err != nil {
		t.Fatalf("refresh was not shared: %v", err)
	}
}
