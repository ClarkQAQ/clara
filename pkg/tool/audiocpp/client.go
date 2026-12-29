// Package audiocpp implements the HTTP protocol of audiocpp_server.
package audiocpp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"clara/pkg/util/httputil"
)

type Client struct {
	Endpoint string
	Model    string
	HTTP     interface {
		Do(*http.Request) (*http.Response, error)
	}
}

type StatusError int

func (s StatusError) Error() string { return fmt.Sprintf("audio.cpp: HTTP %d", s) }

func (c Client) Request(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	base := strings.TrimSuffix(strings.TrimRight(c.Endpoint, "/"), "/v1")
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, base+"/v1/"+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := c.HTTP
	if client == nil {
		client = httputil.Client(0)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, StatusError(res.StatusCode)
	}
	return res, nil
}

// StreamRejected only matches route or parameter rejections before an SSE
// response starts. Interrupted requests and inference errors must not be replayed.
func StreamRejected(err error) bool {
	return errors.Is(err, StatusError(http.StatusBadRequest)) ||
		errors.Is(err, StatusError(http.StatusNotFound)) ||
		errors.Is(err, StatusError(http.StatusMethodNotAllowed)) ||
		errors.Is(err, StatusError(http.StatusNotImplemented))
}

type Model struct {
	ID     string `json:"id"`
	Family string `json:"family"`
	Task   string `json:"task"`
	Mode   string `json:"mode"`
	Spec   struct {
		UI struct {
			Voices []string `json:"builtin_voices"`
		} `json:"ui"`
	} `json:"spec"`
	Params []struct {
		Name   string            `json:"name"`
		Values []json.RawMessage `json:"values"`
	} `json:"params"`
}

func (m Model) BuiltinVoices() []string {
	voices := slices.Clone(m.Spec.UI.Voices)
	for _, param := range m.Params {
		if param.Name != "voice_id" {
			continue
		}
		for _, value := range param.Values {
			var id string
			if json.Unmarshal(value, &id) == nil && id != "" {
				voices = append(voices, id)
			}
		}
	}
	slices.Sort(voices)
	return slices.Compact(voices)
}

func (c Client) Models(ctx context.Context, voices bool) ([]Model, error) {
	path := "models"
	if voices {
		path += "?include_spec=true&include_params=true"
	}
	res, err := c.Request(ctx, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var catalog struct {
		Data []Model `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&catalog); err != nil {
		return nil, err
	}
	return catalog.Data, nil
}

// Lookup returns no capabilities for a manually configured model when
// discovery fails. Its regular endpoint may still be usable.
func (c Client) Lookup(ctx context.Context, task string) Model {
	models, _ := c.Models(ctx, false)
	for _, model := range models {
		if model.ID == c.Model && model.Task == task {
			return model
		}
	}
	return Model{}
}

func (c Client) Voices(ctx context.Context) ([]string, error) {
	res, err := c.Request(ctx, "audio/voices?model="+url.QueryEscape(c.Model), "", nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var catalog struct {
		Voices []string `json:"voices"`
	}
	if err := json.NewDecoder(res.Body).Decode(&catalog); err != nil {
		return nil, err
	}
	return catalog.Voices, nil
}

// ReadEvents consumes audio.cpp's single-line SSE data frames. The final
// task event can contain a second copy of the entire generated recording.
func ReadEvents(r io.Reader, handle func([]byte) (bool, error)) error {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			if bytes.Equal(data, []byte("[DONE]")) {
				return io.ErrUnexpectedEOF
			}
			if len(data) > 0 {
				done, err := handle(data)
				if err != nil || done {
					return err
				}
			}
		}
		if err != nil {
			return io.ErrUnexpectedEOF
		}
	}
}
