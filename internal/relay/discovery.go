package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"clara/internal/apperror"
)

var ErrDiscovery = apperror.New("model_discovery_failed", "Could not fetch upstream models")

func (s *Service) DiscoverModels(ctx context.Context, channel Channel) ([]string, error) {
	switch channel.Kind {
	case ChannelKindCodex:
		// Pi 295ba95e, packages/ai/catalog/providers/openai-codex.ts.
		return []string{
			"gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol",
			"gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "gpt-6-sol",
			"gpt-6-luna", "gpt-5.6-luna", "gpt-5.6-sol", "gpt-5.6-terra",
		}, nil
	case "":
	default:
		return nil, ErrRoute
	}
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
					return nil, apperror.Wrap(ErrDiscovery, "model_discovery_key_required", "Enter the key for the new upstream address", nil)
				}
			}
			for _, header := range channel.Headers {
				if header.Value == nil {
					return nil, apperror.Wrap(ErrDiscovery, "model_discovery_header_required", "Enter the header value for the new upstream address", nil)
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
		return nil, fmt.Errorf("%w (HTTP %d)", ErrDiscovery, resp.StatusCode)
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var catalog struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &catalog) != nil || catalog.Data == nil {
		return nil, apperror.Wrap(ErrDiscovery, "model_discovery_response_invalid", "The response did not contain a valid list of models", nil)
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
