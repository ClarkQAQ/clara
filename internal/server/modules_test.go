package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/transport"
	"github.com/labstack/echo/v5"
	"github.com/samber/do/v2"
)

func TestModuleServicesPerServer(t *testing.T) {
	type state struct{ id int }
	oldServices, oldRoutes := serviceInstallers, httpRoutes
	defer func() { serviceInstallers, httpRoutes = oldServices, oldRoutes }()
	calls := 0
	serviceInstallers = map[string]serviceInstaller{"test": func(i do.Injector) {
		calls++
		do.ProvideValue(i, &state{id: calls})
	}}
	httpRoutes = map[string]httpRoutesInstaller{"test": func(h transport.Host, g *echo.Group) {
		value := do.MustInvoke[*state](h.Services)
		g.GET("/sample", func(c *echo.Context) error { return c.JSON(http.StatusOK, value.id) })
	}}
	first, second := testLibrary(t, 0).app, testLibrary(t, 0).app
	for _, app := range []*Server{first, second, first} {
		host := app.endpoints().rpcHost()
		if got := do.MustInvoke[*Context](host.Services); got != &app.Context {
			t.Fatal("module routes must share the owning server's endpoint context")
		}
		state1 := do.MustInvoke[*state](host.Services)
		w := httptest.NewRecorder()
		app.Handler(app.Auth.Config).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/sample", nil))
		want := "1"
		if app == second {
			want = "2"
		}
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want || state1 != do.MustInvoke[*state](app.endpoints().rpcHost().Services) {
			t.Fatalf("%d %q", w.Code, w.Body.String())
		}
	}
	if calls != 2 {
		t.Fatalf("service registered %d times", calls)
	}
}
