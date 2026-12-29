// Package sdcpp connects to the OpenAI image API served by sd-server.
package sdcpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"

	"clara/pkg/util/httputil"
)

type Client struct {
	Endpoint string
	Model    string
	Key      string
}

// Generate requests one PNG. Providing a reference switches to the edit endpoint.
func (c Client) Generate(ctx context.Context, prompt, size string, reference []byte) ([]byte, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("image prompt is required")
	}
	endpoint := strings.TrimSuffix(strings.TrimRight(c.Endpoint, "/"), "/v1") + "/v1/images/"
	var body bytes.Buffer
	fields := map[string]string{"prompt": prompt, "output_format": "png"}
	if size != "" {
		fields["size"] = size
	}
	if c.Model != "" {
		fields["model"] = c.Model
	}
	contentType := "application/json"
	if reference == nil {
		endpoint += "generations"
		if err := json.NewEncoder(&body).Encode(fields); err != nil {
			return nil, err
		}
	} else {
		if len(reference) == 0 {
			return nil, errors.New("empty image reference")
		}
		endpoint += "edits"
		writer := multipart.NewWriter(&body)
		for name, value := range fields {
			if err := writer.WriteField(name, value); err != nil {
				return nil, err
			}
		}
		file, err := writer.CreateFormFile("image[]", "reference")
		if err != nil {
			return nil, err
		}
		if _, err = file.Write(reference); err != nil {
			return nil, err
		}
		if err = writer.Close(); err != nil {
			return nil, err
		}
		contentType = writer.FormDataContentType()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := httputil.Client(0).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sd.cpp image request failed: %s", resp.Status)
	}
	var out struct {
		Data []struct {
			Bytes []byte `json:"b64_json"`
		} `json:"data"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode sd.cpp image: %w", err)
	}
	if len(out.Data) != 1 {
		return nil, errors.New("sd.cpp did not return exactly one image")
	}
	if _, err := png.DecodeConfig(bytes.NewReader(out.Data[0].Bytes)); err != nil {
		return nil, errors.New("sd.cpp did not return the requested PNG image")
	}
	return out.Data[0].Bytes, nil
}
