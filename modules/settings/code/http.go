package setting

import (
	"net/http"
	"time"

	"clara/pkg/model"
	"clara/pkg/util/httputil"
)

type requestClient struct {
	timeout, idle          time.Duration
	waitSource, idleSource string
}

func (c requestClient) Do(req *http.Request) (*http.Response, error) {
	watch := (model.OutputTimeouts{Wait: c.timeout, Idle: c.idle, WaitSource: c.waitSource, IdleSource: c.idleSource}).Start(req.Context())
	resp, err := httputil.Client(0).Do(watch.Request(req))
	if err != nil {
		defer watch.Close()
		if cause := watch.Err(); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	resp.Body = watch.Body(resp, nil)
	return resp, nil
}
