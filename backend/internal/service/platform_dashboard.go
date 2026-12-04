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
	repo, ok := s.usageRepo.(platformDashboardReader)
	if !ok {
		return nil, fmt.Errorf("usage repository does not support platform dashboard")
	}
	now := timezone.Now()
	midnight := timezone.StartOfDay(now)
	day := midnight.Format(time.DateOnly)
	history, err := loadPlatformSnapshot(ctx, s, "history/"+day, time.Hour, func(ctx context.Context) (*usagestats.PlatformHistory, error) {
		return repo.GetPlatformHistory(ctx, midnight)
	})
	if err != nil {
		return nil, fmt.Errorf("load platform history: %w", err)
	}
	live, err := loadPlatformSnapshot(ctx, s, "live/"+day, 30*time.Second, func(ctx context.Context) (*usagestats.PlatformLive, error) { return repo.GetPlatformLive(ctx, now) })
	if err != nil {
		return nil, fmt.Errorf("load platform live usage: %w", err)
	}
	return &usagestats.PlatformDashboard{PlatformHistory: *history, PlatformLive: *live}, nil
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
