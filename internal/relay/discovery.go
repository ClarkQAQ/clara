package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

var ErrDiscovery = errors.New("无法拉取上游模型")

func (s *Service) DiscoverModels(ctx context.Context, channel Channel) ([]string, error) {
	target, err := endpoint(channel.Endpoint)
	if err != nil {
		return nil, err
	}
	var previous credentials
	if channel.ID != "" {
		stored, values, err := s.channel(ctx, s.DB.Client, channel.ID)
		if err != nil {
			return nil, err
		}
		source, err := endpoint(stored.Endpoint)
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(source.Host, target.Host) && source.Scheme == target.Scheme {
			previous = values
		} else {
			for _, key := range channel.Keys {
				if key.Enabled && key.ID != "" && key.Secret == nil {
					return nil, fmt.Errorf("%w，请为新上游地址重新填写密钥", ErrDiscovery)
				}
			}
			for _, header := range channel.Headers {
				if header.Value == nil {
					return nil, fmt.Errorf("%w，请为新上游地址重新填写 Header 值", ErrDiscovery)
				}
			}
		}
	}
	secrets, err := channelCredentials(&channel, previous)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL(channel.Endpoint)+"/models", nil)
	if err != nil {
		return nil, ErrDiscovery
	}
	req.Header.Set("Accept", "application/json")
	key, headers := upstreamCredentials(channel, secrets)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	applyHeaders(req, headers)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ErrDiscovery
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w（HTTP %d）", ErrDiscovery, resp.StatusCode)
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var catalog struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &catalog) != nil || catalog.Data == nil {
		return nil, fmt.Errorf("%w，响应不是有效的模型列表", ErrDiscovery)
	}
	ids := make(map[string]struct{}, len(catalog.Data))
	for _, model := range catalog.Data {
		if value := strings.TrimSpace(model.ID); value != "" && len(value) <= 255 {
			ids[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	slices.Sort(result)
	return result, nil
}
