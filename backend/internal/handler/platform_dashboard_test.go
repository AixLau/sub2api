package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type platformDashboardFixture struct {
	service.UsageLogRepository
	historyCalls int
	liveCalls    int
}

func (r *platformDashboardFixture) GetPlatformHistory(context.Context, time.Time) (*usagestats.PlatformHistory, error) {
	r.historyCalls++
	return &usagestats.PlatformHistory{MonthTokens: 120}, nil
}
func (r *platformDashboardFixture) GetPlatformLive(context.Context, time.Time) (*usagestats.PlatformLive, error) {
	r.liveCalls++
	if r.liveCalls == 1 {
		return nil, errors.New("temporary database error")
	}
	return &usagestats.PlatformLive{TodayTokens: 12}, nil
}
func TestDashboardPlatformAuthenticationAndSharedSnapshot(t *testing.T) {
	r := &platformDashboardFixture{}
	h := NewUsageHandler(service.NewUsageService(r, nil, nil, nil), nil, nil, nil, nil)
	get := func(userID int64, section string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/usage/dashboard/platform?section="+section, nil)
		if userID > 0 {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
		}
		h.DashboardPlatform(c)
		return w
	}
	require.Equal(t, 401, get(0, "live").Code)
	require.Zero(t, r.historyCalls)
	require.Equal(t, 500, get(7, "live").Code)
	require.Zero(t, r.historyCalls)
	first := get(7, "")
	require.Equal(t, 200, first.Code)
	require.Contains(t, first.Body.String(), `"today_tokens":12`)
	require.Equal(t, first.Body.String(), get(8, "").Body.String())
	live := get(8, "live")
	require.Equal(t, 200, live.Code)
	require.NotContains(t, live.Body.String(), "month_tokens")
	history := get(8, "history")
	require.Equal(t, 200, history.Code)
	require.NotContains(t, history.Body.String(), "today_tokens")
	require.Equal(t, 400, get(8, "invalid").Code)
	require.Equal(t, 1, r.historyCalls)
	require.Equal(t, 2, r.liveCalls)
}
