package sdcpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestImageRequests(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []bool{false, true} {
		var reference []byte
		if edit {
			reference = buf.Bytes()
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer local-token" {
				t.Error("bad request or authorization")
			}
			if edit {
				if r.URL.Path != "/v1/images/edits" || r.FormValue("prompt") != "dog" || r.FormValue("size") != "768x512" || r.FormValue("model") != "fixture" || r.FormValue("output_format") != "png" {
					t.Errorf("edit: %s %v", r.URL, r.Form)
				}
				file, _, err := r.FormFile("image[]")
				if err != nil {
					t.Error(err)
					return
				}
				defer file.Close()
				body, err := io.ReadAll(file)
				if err != nil || !bytes.Equal(body, reference) {
					t.Error("reference missing")
				}
			} else {
				var fields map[string]string
				err := json.NewDecoder(r.Body).Decode(&fields)
				if err != nil || r.URL.Path != "/v1/images/generations" || fields["prompt"] != "dog" || fields["size"] != "768x512" || fields["model"] != "fixture" || fields["output_format"] != "png" {
					t.Errorf("generation: %s %v %v", r.URL, fields, err)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"b64_json": buf.Bytes()}}})
		}))
		c := Client{Endpoint: server.URL + "/v1/", Model: "fixture", Key: "local-token"}
		data, err := c.Generate(t.Context(), "dog", "768x512", reference)
		server.Close()
		if err != nil || !bytes.Equal(data, buf.Bytes()) {
			t.Fatalf("image request: %v", err)
		}
	}
}

func TestImageRequestFailures(t *testing.T) {
	for _, body := range []string{"", `{"data":[]}`, `{"data":[{"b64_json":"!"}]}`, `{"data":[{"b64_json":"MTIz"}]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == "" {
				w.WriteHeader(http.StatusBadGateway)
			}
			io.WriteString(w, body)
		}))
		c := Client{Endpoint: server.URL}
		if _, err := c.Generate(t.Context(), "dog", "", nil); err == nil {
			t.Error("accepted invalid response")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.Generate(ctx, "dog", "", nil); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		server.Close()
	}
}
