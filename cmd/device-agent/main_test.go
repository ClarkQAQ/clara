package main

import (
	"context"
	"testing"

	"clara/internal/deviceagent"
)

func TestTrayStatus(t *testing.T) {
	for _, test := range []struct {
		state deviceagent.Status
		label string
	}{
		{deviceagent.Status{State: deviceagent.SignedOut}, "未授权"},
		{deviceagent.Status{State: deviceagent.Authorizing}, "授权中"},
		{deviceagent.Status{State: deviceagent.Connecting, Instance: "https://cloud.test"}, "连接中 · cloud.test"},
		{deviceagent.Status{State: deviceagent.Connected, Instance: "http://localhost:8080"}, "已连接 · localhost:8080"},
		{deviceagent.Status{State: deviceagent.Reconnecting}, "重连中"},
		{deviceagent.Status{State: deviceagent.Paused}, "已暂停"},
		{deviceagent.Status{State: deviceagent.SignedOut, Err: context.DeadlineExceeded}, "授权超时"},
	} {
		if label := statusLabel(test.state); label != test.label {
			t.Errorf("expected %q, got %q", test.label, label)
		}
	}
}
