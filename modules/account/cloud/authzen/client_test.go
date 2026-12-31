package authzen

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/settings/cloud"
)

const (
	testToken  = "fixture-service-credential"
	testPubkey = "79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"
)

func TestGatewayAdmission(t *testing.T) {
	for _, discover := range []bool{false, true} {
		t.Run(fmt.Sprintf("discovery=%t", discover), func(t *testing.T) {
			var origin string
			var evaluations, discoveries atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "GET " + discoveryPath:
					discoveries.Add(1)
					if r.Header.Get("Authorization") != "" {
						t.Error("discovery received service credentials")
					}
					fmt.Fprintf(w, `{"policy_decision_point":%q,"access_evaluation_endpoint":%q}`, origin, origin+"/access/v1/evaluation")
				case "POST /access/v1/evaluation":
					evaluations.Add(1)
					if r.Header.Get("Authorization") != "Bearer "+testToken || r.Header.Get("Content-Type") != "application/json" {
						t.Error("evaluation did not send its credential and JSON content type")
					}
					var body evaluation
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode evaluation: %v", err)
					}
					if body.Subject != (entity{Type: "nostr-pubkey", ID: testPubkey}) ||
						body.Resource != (entity{Type: "nostr-bunker", ID: origin}) {
						t.Errorf("unexpected evaluation: %+v", body)
					}
					switch body.Action.Name {
					case "is_custodied":
						fmt.Fprint(w, `{"decision":true}`)
					case "is_custodied_and_phone_verified":
						fmt.Fprint(w, `{"decision":false}`)
					default:
						t.Errorf("unexpected evaluation action: %s", body.Action.Name)
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer gateway.Close()
			origin = gateway.URL
			cfg := config.Env{NostrAuthZENToken: testToken, NostrAuthZENCacheTTL: time.Minute}
			if discover {
				cfg.NostrAuthZENPDPURL = origin
			} else {
				cfg.NostrAuthZENEvaluationURL = origin + "/access/v1/evaluation"
			}
			client, err := New(t.Context(), cfg)
			if err != nil || !client.Configured() {
				t.Fatalf("new client: %v", err)
			}
			defer client.Close()
			for _, check := range []struct {
				policy   runtimesettings.NostrAdmission
				revision int64
				want     error
			}{
				{runtimesettings.NostrAdmissionCustodied, 1, nil},
				{runtimesettings.NostrAdmissionCustodied, 1, nil},
				{runtimesettings.NostrAdmissionPhoneVerified, 1, ErrDenied},
				{runtimesettings.NostrAdmissionPhoneVerified, 1, ErrDenied},
				{runtimesettings.NostrAdmissionOff, 2, nil},
				{runtimesettings.NostrAdmissionCustodied, 3, nil},
			} {
				if err := client.Check(t.Context(), testPubkey, check.policy, check.revision); !errors.Is(err, check.want) {
					t.Fatalf("check %v: got %v, want %v", check, err, check.want)
				}
			}
			if count := evaluations.Load(); count != 3 {
				t.Fatalf("evaluations = %d, want 3", count)
			}
			if count := discoveries.Load(); (count == 1) != discover {
				t.Fatalf("discoveries = %d, discovery=%t", count, discover)
			}
		})
	}
}

func TestGatewayDoesNotCacheFailures(t *testing.T) {
	var checks atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch checks.Add(1) {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			fmt.Fprint(w, `{"decision":null}`)
		case 3:
			fmt.Fprint(w, `{"decision":true,"decision":false}`)
		case 4:
			fmt.Fprint(w, `{"decision":true}`)
		default:
			t.Error("completed decision missed the cache")
		}
	}))
	defer gateway.Close()
	client, err := New(t.Context(), config.Env{
		NostrAuthZENEvaluationURL: gateway.URL, NostrAuthZENToken: testToken, NostrAuthZENCacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, want := range []error{ErrUnavailable, ErrUnavailable, ErrUnavailable, nil, nil} {
		if err := client.Check(t.Context(), testPubkey, runtimesettings.NostrAdmissionCustodied, 0); !errors.Is(err, want) {
			t.Fatalf("check: got %v, want %v", err, want)
		}
	}
}

func TestGatewayRechecksExpiredDecision(t *testing.T) {
	var evaluations atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"decision":%t}`, evaluations.Add(1) == 1)
	}))
	defer gateway.Close()
	const ttl = 25 * time.Millisecond
	client, err := New(t.Context(), config.Env{
		NostrAuthZENEvaluationURL: gateway.URL + "/access/v1/evaluation", NostrAuthZENToken: testToken,
		NostrAuthZENCacheTTL: ttl,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	const requirement = runtimesettings.NostrAdmissionPhoneVerified
	if err := client.Check(t.Context(), testPubkey, requirement, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * ttl)
	if err := client.Check(t.Context(), testPubkey, requirement, 0); !errors.Is(err, ErrDenied) || evaluations.Load() != 2 {
		t.Fatalf("expired decision was not rechecked: %v, evaluations = %d", err, evaluations.Load())
	}
}

func TestGatewayRechecksEveryDecisionWhenCacheIsDisabled(t *testing.T) {
	var discoveries, evaluations atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + discoveryPath:
			discoveries.Add(1)
			origin := "http://" + r.Host
			fmt.Fprintf(w, `{"policy_decision_point":%q,"access_evaluation_endpoint":%q}`, origin, origin+"/access/v1/evaluation")
		case "POST /access/v1/evaluation":
			fmt.Fprintf(w, `{"decision":%t}`, evaluations.Add(1) != 2)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	client, err := New(t.Context(), config.Env{NostrAuthZENPDPURL: gateway.URL, NostrAuthZENToken: testToken})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	for _, want := range []error{nil, ErrDenied, nil} {
		if err := client.Check(t.Context(), testPubkey, runtimesettings.NostrAdmissionCustodied, 1); !errors.Is(err, want) {
			t.Fatalf("check: got %v, want %v", err, want)
		}
	}
	if discover, evaluate := discoveries.Load(), evaluations.Load(); discover != 1 || evaluate != 3 {
		t.Fatalf("got %d discoveries and %d evaluations, want 1 and 3", discover, evaluate)
	}
}

func TestGatewayDeclinesCrossOriginDiscoveryAndRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request to another origin")
	}))
	defer other.Close()
	for _, discover := range []bool{false, true} {
		t.Run(fmt.Sprintf("discovery=%t", discover), func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == discoveryPath {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"policy_decision_point":%q,"access_evaluation_endpoint":%q}`, "http://"+r.Host, other.URL+"/evaluation")
					return
				}
				http.Redirect(w, r, other.URL+"/evaluation", http.StatusTemporaryRedirect)
			}))
			defer gateway.Close()
			cfg := config.Env{NostrAuthZENToken: testToken}
			if discover {
				cfg.NostrAuthZENPDPURL = gateway.URL
			} else {
				cfg.NostrAuthZENEvaluationURL = gateway.URL + "/evaluation"
			}
			client, err := New(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.Check(t.Context(), testPubkey, runtimesettings.NostrAdmissionCustodied, 0); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("check: %v", err)
			}
		})
	}
}

func TestGatewayConfiguration(t *testing.T) {
	client, err := New(t.Context(), config.Env{})
	if err != nil || client.Configured() || client.Check(t.Context(), testPubkey, runtimesettings.NostrAdmissionOff, 0) != nil {
		t.Fatalf("empty config: %v, %v", client, err)
	}
	client.Close()
	if err := client.Check(t.Context(), testPubkey, runtimesettings.NostrAdmissionCustodied, 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("required check with no gateway: %v", err)
	}
	for _, tc := range []struct {
		cfg  config.Env
		want string
	}{
		{config.Env{NostrAuthZENPDPURL: "http://auth.test"}, "invalid NOSTR_AUTHZEN_TOKEN"},
		{config.Env{NostrAuthZENPDPURL: "http://auth.test", NostrAuthZENEvaluationURL: "http://auth.test/eval", NostrAuthZENToken: testToken}, "set exactly one"},
		{config.Env{NostrAuthZENPDPURL: "http://auth.test/tenant", NostrAuthZENToken: testToken}, "NOSTR_AUTHZEN_PDP_URL must be an HTTP or HTTPS origin"},
		{config.Env{NostrAuthZENPDPURL: "http://auth.test", NostrAuthZENToken: "invalid token"}, "invalid NOSTR_AUTHZEN_TOKEN"},
		{config.Env{NostrAuthZENCacheTTL: -time.Second}, "NOSTR_AUTHZEN_CACHE_TTL must be zero or positive"},
	} {
		if client, err := New(t.Context(), tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			client.Close()
			t.Errorf("configuration error = %v, want %q", err, tc.want)
		}
	}
	for input, want := range map[string]string{
		"http://AUTH.test:080/access/v1/evaluation": "http://auth.test",
		"https://AUTH.test:0443/eval":               "https://auth.test",
		"http://[::1]:10086/eval":                   "http://[::1]:10086",
		"http://gulugulu-auth:8080/eval":            "http://gulugulu-auth:8080",
	} {
		_, origin, err := parseEndpoint(input)
		if err != nil || origin != want {
			t.Errorf("origin for %s: got %s, %v; want %s", input, origin, err, want)
		}
	}
}
