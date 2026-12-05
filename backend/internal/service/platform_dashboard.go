package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

type platformDashboardReader interface {
	GetPlatformHistory(context.Context, time.Time) (*usagestats.PlatformHistory, error)
	GetPlatformLive(context.Context, time.Time) (*usagestats.PlatformLive, error)
}

// All users share the same snapshot. Closed days need not be re-scanned on
// every refresh of the live panel. Date keys also invalidate both at midnight.
func (s *UsageService) GetPlatformDashboard(ctx context.Context) (*usagestats.PlatformDashboard, error) {
	now := timezone.Now()
	history, err := s.getPlatformHistory(ctx, now)
	if err != nil {
		return nil, err
	}
	live, err := s.getPlatformLive(ctx, now)
	if err != nil {
		return nil, err
	}
	return &usagestats.PlatformDashboard{PlatformHistory: *history, PlatformLive: *live}, nil
}

func (s *UsageService) GetPlatformHistory(ctx context.Context) (*usagestats.PlatformHistory, error) {
	return s.getPlatformHistory(ctx, timezone.Now())
}
func (s *UsageService) getPlatformHistory(ctx context.Context, now time.Time) (*usagestats.PlatformHistory, error) {
	repo, ok := s.usageRepo.(platformDashboardReader)
	if !ok {
		return nil, fmt.Errorf("usage repository does not support platform dashboard")
	}
	midnight := timezone.StartOfDay(now)
	return loadPlatformSnapshot(ctx, s, "history/"+midnight.Format(time.DateOnly), time.Hour, func(ctx context.Context) (*usagestats.PlatformHistory, error) {
		return repo.GetPlatformHistory(ctx, midnight)
	})
}

func (s *UsageService) GetPlatformLive(ctx context.Context) (*usagestats.PlatformLive, error) {
	return s.getPlatformLive(ctx, timezone.Now())
}
func (s *UsageService) getPlatformLive(ctx context.Context, now time.Time) (*usagestats.PlatformLive, error) {
	repo, ok := s.usageRepo.(platformDashboardReader)
	if !ok {
		return nil, fmt.Errorf("usage repository does not support platform dashboard")
	}
	return loadPlatformSnapshot(ctx, s, "live/"+now.Format(time.DateOnly), 30*time.Second, func(ctx context.Context) (*usagestats.PlatformLive, error) { return repo.GetPlatformLive(ctx, now) })
}

func loadPlatformSnapshot[T any](ctx context.Context, s *UsageService, key string, ttl time.Duration, load func(context.Context) (*T, error)) (*T, error) {
	if cached, ok := s.platformCache.Get(key); ok {
		return cached.(*T), nil
	}
	result := s.dashboardStatsGroup.DoChan("platform/"+key, func() (any, error) {
		if cached, ok := s.platformCache.Get(key); ok {
			return cached, nil
		}
		// The first viewer may leave while other viewers still await the query.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		data, err := load(readCtx)
		if err != nil {
			return nil, err
		}
		s.platformCache.Set(key, data, ttl)
		return data, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case loaded := <-result:
		if loaded.Err != nil {
			return nil, loaded.Err
		}
		return loaded.Val.(*T), nil
	}
}
