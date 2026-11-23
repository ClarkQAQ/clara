package relay

import (
	"context"
	"slices"
	"sync"

	"clara-cloud/ent"
	"clara-cloud/internal/cache"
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
		catalog:  cache.New[catalogAudience, []Model](cache.ModelCatalog),
		models:   cache.New[string, Model](cache.Model),
		channels: cache.New[string, *channelSnapshot](cache.Channel),
	}
}

func (s *Service) Close() {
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
	if s.routing.models == nil {
		return s.loadModel(ctx, id)
	}
	s.routing.mu.RLock()
	defer s.routing.mu.RUnlock()
	return s.routing.models.Get(ctx, id, s.loadModel)
}

func (s *Service) loadModel(ctx context.Context, id string) (Model, error) {
	value, err := modelConfig(ctx, s.DB.Client, id)
	if ent.IsNotFound(err) && id == s.Config.Model && s.Config.ModelEndpoint != "" {
		return s.environmentModel(), nil
	}
	return value, err
}

func (s *Service) cachedChannel(ctx context.Context, id string) (*channelSnapshot, error) {
	if s.routing.channels == nil {
		return loadChannel(ctx, s.DB.Client, id)
	}
	s.routing.mu.RLock()
	defer s.routing.mu.RUnlock()
	return s.routing.channels.Get(ctx, id, func(ctx context.Context, id string) (*channelSnapshot, error) {
		return loadChannel(ctx, s.DB.Client, id)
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
			}
			price.WeeklySchedule = &schedule
		}
		value.Price = &price
	}
	return cloned
}
