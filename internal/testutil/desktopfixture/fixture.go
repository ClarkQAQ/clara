// Package desktopfixture connects a foreground connector to an in-process Cloud service.
package desktopfixture

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"clara/internal/device"
	"clara/internal/deviceagent"
	"github.com/coder/websocket"
)

func Home(t testing.TB) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.ToSlash(home)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return home, path
}

func Connect(t testing.TB, service *device.Service, account, id string) {
	t.Helper()
	ctx := t.Context()
	login, err := service.DB.Session.Create().SetID("session-" + id).SetAccountID(account).SetDesktop(true).
		SetClientID(id).SetDeviceName("Device fixture").SetPlatform(runtime.GOOS).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var handlers sync.WaitGroup
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		service.ServeDesktop(r.Context(), login, conn, func(context.Context) error { return nil })
	}))
	t.Cleanup(func() {
		site.Close()
		handlers.Wait()
	})
	config := t.TempDir()
	if err := os.Mkdir(filepath.Join(config, "cloud"), 0700); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(deviceagent.Session{Device: id, Account: account, Instance: site.URL, Token: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "cloud", "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- deviceagent.Run(ctx, config, nil, func(deviceagent.State) {}) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		devices, err := service.Desktops(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		for _, desktop := range devices {
			if desktop.ID == id && desktop.Online {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("device did not connect")
}
