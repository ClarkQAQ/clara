package speech

import (
	"reflect"
	"sync"

	"clara-cloud/internal/runtimesettings"
)

// Runtime reuses a client while its voice configuration is unchanged.
type Runtime struct {
	settings *runtimesettings.Store
	httpURL  string
	wsURL    string

	mu     sync.Mutex
	last   runtimesettings.Speech
	client *Client
}

func NewRuntime(settings *runtimesettings.Store, httpURL, wsURL string) *Runtime {
	return &Runtime{settings: settings, httpURL: httpURL, wsURL: wsURL}
}

func (r *Runtime) Client() *Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.settings.Speech()
	if r.client == nil || !reflect.DeepEqual(r.last, current) {
		r.client.Close()
		r.client = newClient(r.httpURL, r.wsURL, current)
		r.last = current
	}
	return r.client
}

func (r *Runtime) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.client.Close()
}
