//go:build integration

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestPlatformDashboardReportingWindows(t *testing.T) {
	verifyPlatformReporting(t, integrationDB)
}

func verifyPlatformReporting(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	// A session-local table lets us control the full global population and keep
	// the hard midnight boundary independent of other tests and their fixtures.
	_, err = tx.Exec(`CREATE TEMP TABLE usage_logs (created_at timestamptz, user_id bigint,
 source text, model text, requested_model text, stream boolean, first_token_ms integer,
 input_tokens integer, output_tokens integer, cache_creation_tokens integer, cache_read_tokens integer) ON COMMIT DROP`)
	require.NoError(t, err)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, loc)
	hour := day.Add(12 * time.Hour)
	now := hour.Add(17 * time.Minute)
	repo := &usageLogRepository{sql: tx}
	empty, err := repo.GetPlatformHistory(ctx, day)
	require.NoError(t, err)
	require.Nil(t, empty.MeanFirstTokenMS)
	require.Empty(t, empty.Models)
	require.Len(t, empty.Days, 7)
	insert := func(at time.Time, user int, source, model string, latency any) {
		t.Helper()
		_, err := tx.Exec(`INSERT INTO usage_logs VALUES ($1,$2,$3,'upstream-private',$4,true,$5,10,20,30,40)`, at, user, source, model, latency)
		require.NoError(t, err)
	}
	insert(day.AddDate(0, 0, -31), 1, "gateway", "outside", nil)
	insert(day.AddDate(0, 0, -14), 1, "gateway", "gpt-6.2-astra", 100)
	insert(day.AddDate(0, 0, -7), 1, "gateway", "gpt-6.2-astra", 200)
	insert(now.AddDate(0, 0, -1).Add(-time.Second), 2, "gateway", "claude-sonnet", nil)
	insert(now.AddDate(0, 0, -1), 2, "gateway", "gemini-3", 300)
	insert(day.Add(-time.Microsecond), 2, "account_test", "private", 500)
	insert(day, 2, "gateway", "gpt-6.2-astra", nil)
	insert(hour.Add(-time.Hour), 3, "gateway", "local", nil)
	insert(hour.Add(-time.Second), 3, "gateway", "local", nil)
	insert(hour, 3, "gateway", "current-hour", nil)
	insert(now, 2, "gateway", "excluded-at-end", nil)
	history, err := repo.GetPlatformHistory(ctx, day)
	require.NoError(t, err)
	require.EqualValues(t, 400, history.MonthTokens)
	require.EqualValues(t, 4, history.MonthRequests)
	require.EqualValues(t, 2, history.ActiveUsers)
	require.EqualValues(t, 200, *history.MeanFirstTokenMS)
	require.EqualValues(t, 100, history.PreviousWeekTokens)
	require.Equal(t, "2026-11-27", history.Days[0].Date)
	require.EqualValues(t, 100, history.Days[0].Tokens)
	require.Zero(t, history.Days[1].Tokens)
	require.EqualValues(t, 200, history.Days[6].Tokens)
	require.Equal(t, "gpt-6.2-astra", history.Models[0].Model)
	require.EqualValues(t, 2, history.Models[0].Requests)
	require.Len(t, history.Models, 3)
	// A second GPT variant must have its own rank. Equal-count models sort by ID;
	// older rows without requested_model use the original customer-facing model.
	for range 3 {
		insert(day.AddDate(0, 0, -9), 1, "gateway", "gpt-6.2-sol", nil)
	}
	_, err = tx.Exec(`INSERT INTO usage_logs VALUES ($1,1,'gateway','gpt-6.1-astra',NULL,true,100,10,20,30,40)`, day.AddDate(0, 0, -8))
	require.NoError(t, err)
	insert(day.AddDate(0, 0, -8), 1, "gateway", "z-model", nil)
	ranked, err := repo.GetPlatformHistory(ctx, day)
	require.NoError(t, err)
	require.EqualValues(t, 9, ranked.MonthRequests)
	require.Equal(t, []usagestats.PlatformModelUsage{
		{Model: "gpt-6.2-sol", Requests: 3}, {Model: "gpt-6.2-astra", Requests: 2},
		{Model: "claude-sonnet", Requests: 1}, {Model: "gemini-3", Requests: 1},
	}, ranked.Models)
	_, err = tx.Exec(`UPDATE usage_logs SET requested_model = NULL, model = 'gpt-6.1-astra' WHERE requested_model = 'claude-sonnet'`)
	require.NoError(t, err)
	ranked, err = repo.GetPlatformHistory(ctx, day)
	require.NoError(t, err)
	require.Equal(t, usagestats.PlatformModelUsage{Model: "gpt-6.1-astra", Requests: 2}, ranked.Models[1])
	live, err := repo.GetPlatformLive(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 400, live.TodayTokens)
	require.EqualValues(t, 100, live.YesterdayToNowTokens)
	require.Len(t, live.HourlyRequests, 24)
	for i, bucket := range live.HourlyRequests {
		require.True(t, bucket.Start.Equal(hour.Add(time.Duration(i-23)*time.Hour)))
		want := int64(0)
		switch i {
		case 22:
			want = 2
		case 11, 23:
			want = 1
		}
		require.Equal(t, want, bucket.Requests, "bucket %d", i)
	}
	// New calls in this hour must update the final bucket before the next hour starts.
	updated, err := repo.GetPlatformLive(ctx, now.Add(time.Second))
	require.NoError(t, err)
	require.EqualValues(t, 2, updated.HourlyRequests[23].Requests)
	// At the boundary, the completed bucket moves left and the new one starts empty.
	next, err := repo.GetPlatformLive(ctx, hour.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 2, next.HourlyRequests[22].Requests)
	require.Zero(t, next.HourlyRequests[23].Requests)
}
