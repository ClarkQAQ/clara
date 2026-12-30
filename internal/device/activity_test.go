package device

import (
	"context"
	"reflect"
	"sync"
	"testing"
)

func TestActivityScope(t *testing.T) {
	var s Service
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run, end := s.TrackActivity(ctx, "one", "chat", "turn")
	defer end()
	parent := WithToolWorkspace(run, "device://box/work%20area")
	child := WithToolWorkspace(run, "sftp://box/child")
	recordActivity(run, "one", "desktop", "box", "/prompt")
	recordActivity(withoutToolWorkspace(parent), "one", "desktop", "box", "/poll")
	recordActivity(parent, "two", "desktop", "box", "/other-account")
	if got := s.ActiveConversations("one", "desktop", "box"); len(got) != 0 {
		t.Fatalf("activity without a dispatched tool: %+v", got)
	}

	other, release := s.TrackActivity(t.Context(), "one", "chat", "other-turn")
	defer release()
	other = WithToolWorkspace(other, "ssh://elsewhere/unrelated")
	var wg sync.WaitGroup
	for _, dir := range []string{"/first", "/first", "/second"} {
		wg.Go(func() {
			recordActivity(parent, "one", "desktop", "box", dir)
			recordActivity(child, "one", "ssh", "box", "")
			recordActivity(other, "one", "desktop", "box", "/first")
			_ = s.ActiveConversations("one", "desktop", "box")
		})
	}
	wg.Wait()
	check := func(kind string, dirs ...string) {
		t.Helper()
		want := []ActiveConversation{{ID: "chat", Directories: dirs}}
		if got := s.ActiveConversations("one", kind, "box"); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s conversations = %+v, want %+v", kind, got, want)
		}
	}
	check("desktop", "/first", "/second", "/work area")
	check("ssh", "/child")
	if got := s.ActiveConversations("two", "desktop", "box"); len(got) != 0 {
		t.Fatalf("other account saw %+v", got)
	}
	cancel()
	check("desktop", "/first")
	if got := s.ActiveConversations("one", "ssh", "box"); len(got) != 0 {
		t.Fatalf("cancelled run retained %+v", got)
	}
	release()
	recordActivity(other, "one", "desktop", "box", "/late")
	if got := s.ActiveConversations("one", "desktop", "box"); len(got) != 0 {
		t.Fatalf("released run retained %+v", got)
	}
}

func TestActivityResume(t *testing.T) {
	var s Service
	old, closeOld := s.TrackActivity(t.Context(), "one", "chat", "turn")
	old = WithToolWorkspace(old, "device://box/old")
	recordActivity(old, "one", "desktop", "box", "")
	current, release := s.TrackActivity(t.Context(), "one", "chat", "turn")
	defer release()
	if got := s.ActiveConversations("one", "desktop", "box"); len(got) != 0 {
		t.Fatalf("restored activity before new device traffic: %+v", got)
	}
	recordActivity(WithToolWorkspace(current, "local:///mnt"), "one", "desktop", "box", "")
	recordActivity(old, "one", "desktop", "box", "/late")
	closeOld()
	got := s.ActiveConversations("one", "desktop", "box")
	if len(got) != 1 || got[0].ID != "chat" || len(got[0].Directories) != 0 {
		t.Fatalf("old execution affected resumed file access: %+v", got)
	}
}
