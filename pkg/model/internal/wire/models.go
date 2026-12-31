package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type modelPage struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
	HasMore bool   `json:"has_more"`
	LastID  string `json:"last_id"`
}

func (c Client) modelPage(ctx context.Context, endpoint string) (modelPage, error) {
	var page modelPage
	resp, err := c.sendRequest(ctx, http.MethodGet, endpoint, nil, c.config)
	if api, ok := errors.AsType[*Error](err); ok {
		return page, fmt.Errorf("fetch models: HTTP %d", api.StatusCode)
	}
	if err != nil {
		return page, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("fetch models: HTTP %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&page); err != nil {
		return page, fmt.Errorf("fetch models: %w", err)
	}
	if page.Data == nil || decoder.Decode(new(any)) != io.EOF {
		return page, errors.New("invalid model list: expected data array")
	}
	return page, nil
}

func (c Client) ModelIDs(ctx context.Context) ([]string, error) {
	base, err := url.Parse(c.config.baseURL)
	if err != nil {
		return nil, err
	}
	endpoint := base.JoinPath("models")
	cursors := map[string]bool{}
	var ids []string
	for {
		page, err := c.modelPage(ctx, endpoint.String())
		if err != nil {
			return nil, err
		}
		for _, item := range page.Data {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				return nil, errors.New("invalid model list: missing model ID")
			}
			ids = append(ids, id)
		}
		if !page.HasMore {
			return ids, ctx.Err()
		}
		cursor := page.LastID
		if cursor == "" && len(page.Data) > 0 {
			cursor = page.Data[len(page.Data)-1].ID
		}
		if cursor == "" || cursors[cursor] {
			return nil, errors.New("model list pagination did not advance")
		}
		cursors[cursor] = true
		query := endpoint.Query()
		query.Set("after", cursor)
		endpoint.RawQuery = query.Encode()
	}
}
