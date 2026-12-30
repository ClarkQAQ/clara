package relay

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/modelchannel"
	"clara/internal/apperror"
	cachepolicy "clara/internal/cache"
	"clara/pkg/util/cache"
	"clara/pkg/util/id"
)

var ErrCatalogExpired = apperror.New("model_catalog_expired", "Model catalog expired. Fetch it again.")

type discoveredCatalog struct {
	owner  string
	models []string
}

func (s *Service) RememberDiscovery(owner string, models []string) string {
	discoveries := s.discoveries.Load()
	if discoveries == nil {
		discoveries = cache.New[string, discoveredCatalog](cachepolicy.Discovery)
		if !s.discoveries.CompareAndSwap(nil, discoveries) {
			discoveries.Close()
			discoveries = s.discoveries.Load()
		}
	}
	key := id.New("catalog")
	discoveries.Set(key, discoveredCatalog{owner: owner, models: slices.Clone(models)})
	return key
}

func (s *Service) discovered(owner, key string) ([]string, error) {
	discoveries := s.discoveries.Load()
	if discoveries == nil {
		return nil, ErrCatalogExpired
	}
	entry, ok := discoveries.GetIfPresent(key)
	if !ok || entry.owner != owner {
		return nil, ErrCatalogExpired
	}
	return entry.models, nil
}

type RoutingOption struct {
	Value, Label, LabelKind     string
	Candidate                   int
	KeyID, ChannelName, KeyName string
}

func RoutingLimit(value int) int {
	if value <= 0 {
		return 30
	}
	return min(value, 100)
}

func (s *Service) RoutingOptions(ctx context.Context, owner, kind, key, search string, limit, offset int, excluded []string) ([]RoutingOption, int, error) {
	search = strings.ToLower(strings.TrimSpace(search))
	if offset < 0 || offset > 1000000 || len(search) > 1024 || len(excluded) > 500 {
		return nil, 0, ErrRoute
	}
	limit = RoutingLimit(limit)
	if kind == "channels" {
		return s.channelOptions(ctx, search, limit, offset)
	}
	var options []RoutingOption
	switch kind {
	case "models", "keys":
		channel, err := channelConfig(ctx, s.DB.Client, key)
		if err != nil {
			return nil, 0, err
		}
		if kind == "models" {
			for _, model := range channel.Models {
				options = append(options, RoutingOption{Value: model, Label: model})
			}
		} else {
			option := RoutingOption{Label: "All enabled keys", LabelKind: "all_enabled_keys"}
			if len(channel.Keys) == 0 && channel.Kind != ChannelKindCodex {
				option = RoutingOption{Label: "No key required", LabelKind: "no_key_required"}
			}
			options = append(options, option)
			for _, key := range channel.Keys {
				if key.available(channel.Kind) {
					options = append(options, RoutingOption{Value: key.ID, Label: key.Name})
				}
			}
		}
	case "targets":
		model, err := modelConfig(ctx, s.DB.Client, key)
		if err != nil {
			return nil, 0, err
		}
		channels, err := s.RoutingChannels(ctx, []Model{model})
		if err != nil {
			return nil, 0, err
		}
		for index, candidate := range model.Candidates {
			channel := channels[candidate.ChannelID]
			if !channel.Enabled {
				continue
			}
			for _, keyID := range enabledKeys(channel, candidate.KeyID) {
				options = append(options, describeTarget(candidate, index, channel, keyID))
			}
		}
	case "discovery":
		models, err := s.discovered(owner, key)
		if err != nil {
			return nil, 0, err
		}
		return discoveryPage(models, excluded, search, limit, offset)
	default:
		return nil, 0, ErrRoute
	}
	return optionPage(options, search, limit, offset)
}

func (s *Service) channelOptions(ctx context.Context, search string, limit, offset int) ([]RoutingOption, int, error) {
	rows, err := s.DB.ModelChannel.Query().Select(modelchannel.FieldID, modelchannel.FieldConfig).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	type match struct {
		RoutingOption
		name string
	}
	var matches []match
	for _, row := range rows {
		channel, err := decodeChannel(row)
		if err != nil {
			return nil, 0, err
		}
		name := asciiLower(channel.Name)
		if !strings.Contains(name, search) && !strings.Contains(asciiLower(row.ID), search) {
			continue
		}
		option := RoutingOption{Value: row.ID, Label: channel.Name, ChannelName: channel.Name}
		if !channel.Enabled {
			option.Label += " (disabled)"
			option.LabelKind = "disabled_channel"
		}
		matches = append(matches, match{RoutingOption: option, name: name})
	}
	slices.SortFunc(matches, func(a, b match) int {
		if order := cmp.Compare(a.name, b.name); order != 0 {
			return order
		}
		return cmp.Compare(a.Value, b.Value)
	})
	var options []RoutingOption
	for _, item := range matches[min(offset, len(matches)):min(offset+limit, len(matches))] {
		options = append(options, item.RoutingOption)
	}
	return options, len(matches), nil
}

func asciiLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}

func discoveryPage(models, excluded []string, search string, limit, offset int) ([]RoutingOption, int, error) {
	skip := make(map[string]bool, len(excluded))
	for _, value := range excluded {
		skip[value] = true
	}
	options := make([]RoutingOption, 0, min(limit, len(models)))
	total := 0
	for _, model := range models {
		if skip[model] || !strings.Contains(strings.ToLower(model), search) {
			continue
		}
		total++
		if total > offset && len(options) < limit {
			options = append(options, RoutingOption{Value: model, Label: model})
		}
	}
	return options, total, nil
}

func optionPage(options []RoutingOption, search string, limit, offset int) ([]RoutingOption, int, error) {
	result := make([]RoutingOption, 0, min(limit, len(options)))
	total := 0
	for _, option := range options {
		if !strings.Contains(strings.ToLower(option.Label), search) {
			continue
		}
		total++
		if total > offset && len(result) < limit {
			result = append(result, option)
		}
	}
	return result, total, nil
}

func (s *Service) RoutingChannels(ctx context.Context, models []Model) (map[string]Channel, error) {
	channels := map[string]Channel{}
	for _, model := range models {
		for _, candidate := range model.Candidates {
			if _, ok := channels[candidate.ChannelID]; ok {
				continue
			}
			channel, err := channelConfig(ctx, s.DB.Client, candidate.ChannelID)
			if err != nil && !ent.IsNotFound(err) {
				return nil, err
			}
			channels[candidate.ChannelID] = channel
		}
	}
	return channels, nil
}

func KeyName(channel Channel, id string) string {
	for _, key := range channel.Keys {
		if key.ID == id {
			return key.Name
		}
	}
	return ""
}

func describeTarget(candidate Candidate, index int, channel Channel, keyID string) RoutingOption {
	keyName := KeyName(channel, keyID)
	label := channel.Name + " · " + candidate.Model
	if keyName != "" {
		label += " · " + keyName
	}
	return RoutingOption{Value: fmt.Sprintf("%d:%s", index, keyID), Label: label, Candidate: index, KeyID: keyID, ChannelName: channel.Name, KeyName: keyName}
}

func ActiveRoutingTarget(model Model, channels map[string]Channel) (RoutingOption, bool) {
	if model.Active < 0 || model.Active >= len(model.Candidates) {
		return RoutingOption{}, false
	}
	candidate := model.Candidates[model.Active]
	channel := channels[candidate.ChannelID]
	keys := enabledKeys(channel, candidate.KeyID)
	if !channel.Enabled || len(keys) == 0 {
		return RoutingOption{}, false
	}
	key := model.ActiveKeyID
	if !slices.Contains(keys, key) {
		key = keys[0]
	}
	return describeTarget(candidate, model.Active, channel, key), true
}
