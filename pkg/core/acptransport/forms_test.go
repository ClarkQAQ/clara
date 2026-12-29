package acptransport

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSessionOutput(t *testing.T) {
	for _, tc := range []struct {
		name, data, session string
	}{
		{"scoped", `{"jsonrpc":"2.0","id":7,"method":"elicitation/create","params":{"_meta":{"example.session":"s1"},"mode":"form"}}`, "s1"},
		{"explicit", `{"jsonrpc":"2.0","id":7,"method":"elicitation/create","params":{"_meta":{"example.session":"s1"},"sessionId":"other"}}`, ""},
		{"absent", `{"method":"elicitation/create","params":{}}`, ""},
		{"unrelated", `{"method":"ping","params":{"_meta":{"example.session":"s1"}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst bytes.Buffer
			w := SessionOutput{Writer: &dst, MetaKey: "example.session"}
			n, err := w.Write([]byte(tc.data))
			if err != nil || n != len(tc.data) {
				t.Fatalf("write %d: %v", n, err)
			}
			if tc.session == "" {
				if dst.String() != tc.data {
					t.Fatalf("unexpected rewrite: %s", dst.String())
				}
				return
			}
			var req struct {
				ID     int
				Params struct {
					SessionID, Mode string
					Meta            map[string]string `json:"_meta"`
				}
			}
			if err := json.Unmarshal(dst.Bytes(), &req); err != nil {
				t.Fatal(err)
			}
			if req.ID != 7 || req.Params.Mode != "form" || req.Params.SessionID != tc.session || req.Params.Meta[w.MetaKey] != tc.session || !bytes.HasSuffix(dst.Bytes(), []byte("\n")) {
				t.Fatalf("invalid frame %q", dst.String())
			}
		})
	}
}

func TestExecMissingCommand(t *testing.T) {
	if err := Exec(t.Context(), nil); err == nil {
		t.Fatal("expected missing ACP command error")
	}
}
