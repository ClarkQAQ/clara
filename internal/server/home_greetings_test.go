package server

import (
	"net/http/httptest"
	"slices"
	"testing"

	"clara/internal/blob"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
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
	read := func(account string) []string {
		t.Helper()
		result, err := client.GetHomeGreetings(ctx, preferenceRequest(&v1.GetHomeGreetingsRequest{}, fixture.token[account]))
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg.Greetings
	}
	defaults := read("one")
	if len(defaults) != 6 {
		t.Fatalf("default greetings: %q", defaults)
	}
	files := fixture.app.Blobs.Scope(blob.HomeGreetings)
	if err := files.Write(ctx, "one", blob.HomeGreetingsPath, []byte(" Good morning \r\n\nWelcome home\n"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if got := read("one"); !slices.Equal(got, []string{"Good morning", "Welcome home"}) {
		t.Fatalf("custom greetings: %q", got)
	}
	if got := read("two"); !slices.Equal(got, defaults) {
		t.Fatalf("other account's greetings: %q", got)
	}
	if err := files.Remove(ctx, "one", blob.HomeGreetingsPath, false); err != nil {
		t.Fatal(err)
	}
	if got := read("one"); !slices.Equal(got, defaults) {
		t.Fatalf("restored greetings: %q", got)
	}
}
