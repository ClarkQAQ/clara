package server

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

func TestGetHomeGreetingsRPC(t *testing.T) {
	fixture := testLibrary(t, 0)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx := t.Context()
	if _, err := client.GetHomeGreetings(ctx, connect.NewRequest(&v1.GetHomeGreetingsRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated home greetings: %v", err)
	}
	read := func(account string, usesDefaults bool) []string {
		t.Helper()
		result, err := client.GetHomeGreetings(ctx, preferenceRequest(&v1.GetHomeGreetingsRequest{}, fixture.token[account]))
		if err != nil {
			t.Fatal(err)
		}
		if result.Msg.UsesDefaults != usesDefaults {
			t.Fatalf("unexpected default detection: %v", result.Msg)
		}
		return result.Msg.Greetings
	}
	defaults := read("one", true)
	if len(defaults) != 6 {
		t.Fatalf("default greetings: %q", defaults)
	}
	files := fixture.app.Blobs.Scope(blob.HomeGreetings)
	if _, err := client.UpdateLocale(ctx, preferenceRequest(&v1.UpdateLocaleRequest{Locale: "en"}, fixture.token["one"])); err != nil {
		t.Fatal(err)
	}
	checkFile := func(content string, want []string, usesDefaults bool) {
		t.Helper()
		if err := files.Write(ctx, "one", blob.HomeGreetingsPath, []byte(content), 0600, false, true); err != nil {
			t.Fatal(err)
		}
		if got := read("one", usesDefaults); !slices.Equal(got, want) {
			t.Fatalf("greetings: %q, want %q", got, want)
		}
		if body, err := files.Read(ctx, "one", blob.HomeGreetingsPath); err != nil || string(body) != content {
			t.Fatalf("existing greeting file changed: %q, %v", body, err)
		}
	}
	checkFile(" Good morning \r\n\nWelcome home\n", []string{"Good morning", "Welcome home"}, false)
	edited := slices.Clone(defaults)
	edited[0] = "Welcome home"
	checkFile(strings.Join(edited, "\n"), edited, false)
	reordered := slices.Clone(defaults)
	reordered[0], reordered[1] = reordered[1], reordered[0]
	checkFile(strings.Join(reordered, "\n"), reordered, false)
	checkFile(strings.Join(defaults, "\r\n"), defaults, true)
	if got := read("two", true); !slices.Equal(got, defaults) {
		t.Fatalf("other account's greetings: %q", got)
	}
	if err := files.Remove(ctx, "one", blob.HomeGreetingsPath, false); err != nil {
		t.Fatal(err)
	}
	if got := read("one", true); !slices.Equal(got, defaults) {
		t.Fatalf("restored greetings: %q", got)
	}
}
