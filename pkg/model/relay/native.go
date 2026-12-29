package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	openai "clara/pkg/model/internal/wire"
	"clara/pkg/util/httputil"
)

func (u Upstream) post(r *http.Request, data fields) (*http.Response, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(u.BaseURL, "/") + strings.TrimPrefix(r.URL.Path, "/v1")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if string(data["stream"]) == "true" {
		req.Header.Set("Accept", "text/event-stream")
	}
	if u.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+u.APIKey)
	}
	for key, values := range u.Headers {
		req.Header[key] = values
	}
	client := u.HTTPClient
	if client == nil {
		client = httputil.Client(0)
	}
	return client.Do(req)
}

func copyUpstreamError(w http.ResponseWriter, resp *http.Response) {
	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func decodeJSON(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func forwardOptions(data fields) fields {
	out := fields{}
	for _, key := range strings.Fields(commonOptions + " store") {
		if raw, ok := data[key]; ok {
			out[key] = raw
		}
	}
	return out
}

func (u Upstream) chat(w http.ResponseWriter, r *http.Request, data fields, alias string) {
	resp, err := u.post(r, data)
	if err != nil {
		writeJSONError(w, 502, "upstream_error", err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		copyUpstreamError(w, resp)
		return
	}
	name, _ := json.Marshal(alias)
	if string(data["stream"]) != "true" {
		var result fields
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || result == nil {
			writeJSONError(w, 502, "upstream_error", "Invalid upstream response")
			return
		}
		result["model"] = name
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	write := func(raw []byte) error {
		_, err := fmt.Fprintf(w, "data: %s\n\n", raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return err
	}
	var options struct {
		IncludeUsage bool `json:"include_usage"`
	}
	_ = json.Unmarshal(data["stream_options"], &options)
	n := 1
	_ = json.Unmarshal(data["n"], &n)
	finished := map[int]bool{}
	decoder := openai.NewEventDecoder(resp.Body)
	for decoder.Next() {
		raw := decoder.Event().Data
		if bytes.Equal(raw, []byte("[DONE]")) {
			if len(finished) == n && n > 0 {
				_ = write(raw)
				return
			}
			break
		}
		var frame fields
		if json.Unmarshal(raw, &frame) != nil || frame == nil {
			break
		}
		if rawError := frame["error"]; rawError != nil && string(rawError) != "null" {
			_ = write(raw)
			return
		}
		var choices []struct {
			Index  int
			Finish string `json:"finish_reason"`
		}
		if json.Unmarshal(frame["choices"], &choices) != nil {
			break
		}
		for _, choice := range choices {
			if choice.Finish != "" && choice.Index >= 0 && choice.Index < n {
				finished[choice.Index] = true
			}
		}
		if frame["model"] != nil {
			frame["model"] = name
		}
		if !options.IncludeUsage {
			delete(frame, "usage")
			if len(choices) == 0 {
				continue
			}
		}
		raw, _ = json.Marshal(frame)
		if write(raw) != nil {
			return
		}
	}
	_ = write([]byte(`{"error":{"code":"upstream_stream_interrupted","message":"Chat Completions stream ended before all choices finished"}}`))
}
