package relay

import (
	"context"
	"slices"
	"sync"

	ent "clara/ent/cloud"
	cachepolicy "clara/internal/cache"
	"clara/pkg/util/cache"
)

type catalogAudience uint8

const (
	catalogAgent catalogAudience = iota
	catalogAPI
)

type routingCache struct {
	// Routing reads wait for a write's commit and cache invalidation together.
	mu       sync.RWMutex
	catalog  *cache.Cache[catalogAudience, []Model]
	models   *cache.Cache[string, Model]
	channels *cache.Cache[string, *channelSnapshot]
}

func newRoutingCache() routingCache {
	return routingCache{
		catalog:  cache.New[catalogAudience, []Model](cachepolicy.ModelCatalog),
		models:   cache.New[string, Model](cachepolicy.Model),
		channels: cache.New[string, *channelSnapshot](cachepolicy.Channel),
	}
}

func (s *Service) Close() {
	s.closeCodexAuthorizations()
	s.sockets.close()
	if s.routing.catalog != nil {
		s.routing.catalog.Close()
		s.routing.models.Close()
		s.routing.channels.Close()
	}
	if discoveries := s.discoveries.Load(); discoveries != nil {
		discoveries.Close()
	}
}

func (s *Service) cachedModels(ctx context.Context, audience catalogAudience) ([]Model, error) {
	if s.routing.catalog == nil {
		return s.visible(ctx, nil, audience)
	}
	s.routing.mu.RLock()
	defer s.routing.mu.RUnlock()
	return s.routing.catalog.Get(ctx, audience, func(ctx context.Context, audience catalogAudience) ([]Model, error) {
		return s.visible(ctx, nil, audience)
	})
}

func (s *Service) cachedModel(ctx context.Context, id string) (Model, error) {
	load := func(ctx context.Context, id string) (Model, error) {
		return modelConfig(ctx, s.DB.Client, id)
	}
	if s.routing.models == nil {
		return load(ctx, id)
	}
	s.routing.mu.RLock()
	defer s.routing.mu.RUnlock()
	return s.routing.models.Get(ctx, id, load)
}

func (s *Service) cachedChannel(ctx context.Context, id string) (*channelSnapshot, error) {
	s.routing.mu.RLock()
	defer s.routing.mu.RUnlock()
	return s.cachedChannelLocked(ctx, s.DB.Client, id)
}

func (s *Service) cachedChannelLocked(ctx context.Context, client *ent.Client, id string) (*channelSnapshot, error) {
	if s.routing.channels == nil {
		return loadChannel(ctx, client, id)
	}
	return s.routing.channels.Get(ctx, id, func(ctx context.Context, id string) (*channelSnapshot, error) {
		return loadChannel(ctx, client, id)
	})
}

func cloneCatalogModels(values []Model) []Model {
	cloned := slices.Clone(values)
	for i := range cloned {
		value := &cloned[i]
		value.Modalities = slices.Clone(value.Modalities)
		value.Efforts = slices.Clone(value.Efforts)
		value.ReasoningLevels = slices.Clone(value.ReasoningLevels)
		value.Candidates = slices.Clone(value.Candidates)
		if value.Price == nil {
			continue
		}
		price := *value.Price
		if price.WeeklySchedule != nil {
			schedule := *price.WeeklySchedule
			schedule.Rules = slices.Clone(schedule.Rules)
			for j := range schedule.Rules {
				schedule.Rules[j].Weekdays = slices.Clone(schedule.Rules[j].Weekdays)
				schedule.Rules[j].TimeRanges = slices.Clone(schedule.Rules[j].TimeRanges)
			}
			price.WeeklySchedule = &schedule
		}
		value.Price = &price
	}
	return cloned
}
