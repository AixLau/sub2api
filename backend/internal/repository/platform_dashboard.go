package repository

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

// The grouping sets share the same time range and database snapshot. Only
// known family labels leave the server, never user-supplied model names.
func (r *usageLogRepository) GetPlatformHistory(ctx context.Context, midnight time.Time) (*usagestats.PlatformHistory, error) {
	model := resolveModelDimensionExpression(usagestats.ModelSourceRequested)
	query := `SELECT day, family, count(*), coalesce(sum(tokens),0),
       count(DISTINCT user_id), avg(first_token_ms) FILTER (WHERE first_token_ms >= 0 AND stream)
 FROM (SELECT (created_at AT TIME ZONE $3)::date::text AS day, user_id, stream, first_token_ms,
        input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens AS tokens,
        CASE WHEN lower(` + model + `) ~ '(^|/)(gpt|chatgpt|codex|o[134]([-./]|$))' THEN 'openai'
             WHEN lower(` + model + `) ~ '(^|/)(claude|anthropic[.]claude)' THEN 'claude'
             WHEN lower(` + model + `) ~ '(^|/)gemini' THEN 'gemini'
             WHEN lower(` + model + `) ~ '(^|/)(kimi|glm|moonshot)' THEN 'kimi_glm'
             ELSE 'other' END AS family
       FROM usage_logs WHERE source='gateway' AND created_at >= $1 AND created_at < $2) usage
 GROUP BY GROUPING SETS ((day),(family),())`
	rows, err := r.sql.QueryContext(ctx, query, midnight.AddDate(0, 0, -30), midnight, midnight.Location().String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := &usagestats.PlatformHistory{Models: []usagestats.PlatformModelUsage{}}
	days := map[string]int64{}
	for rows.Next() {
		var day, family sql.NullString
		var count, tokens, users int64
		var ttft *float64
		if err := rows.Scan(&day, &family, &count, &tokens, &users, &ttft); err != nil {
			return nil, err
		}
		switch {
		case day.Valid:
			days[day.String] = tokens
		case family.Valid:
			stats.Models = append(stats.Models, usagestats.PlatformModelUsage{Family: family.String, Requests: count})
		default:
			stats.MonthRequests = count
			stats.MonthTokens = tokens
			stats.ActiveUsers = users
			stats.MeanFirstTokenMS = ttft
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for offset := -14; offset < 0; offset++ {
		key := midnight.AddDate(0, 0, offset).Format(time.DateOnly)
		if offset < -7 {
			stats.PreviousWeekTokens += days[key]
		} else {
			stats.Days = append(stats.Days, usagestats.PlatformUsageDay{Date: key, Tokens: days[key]})
		}
	}
	sort.Slice(stats.Models, func(i, j int) bool {
		a, b := stats.Models[i], stats.Models[j]
		if a.Requests == b.Requests {
			return a.Family < b.Family
		}
		return a.Requests > b.Requests
	})
	return stats, nil
}

func (r *usageLogRepository) GetPlatformLive(ctx context.Context, now time.Time) (*usagestats.PlatformLive, error) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	// Subtract the local sub-hour portion so half-hour time zones and the two
	// occurrences of a repeated DST hour retain their actual UTC offsets.
	elapsed := time.Duration(now.Minute())*time.Minute + time.Duration(now.Second())*time.Second + time.Duration(now.Nanosecond())
	end := now.Add(-elapsed)
	start := end.Add(-24 * time.Hour)
	stats := &usagestats.PlatformLive{AsOf: now, HourlyRequests: make([]usagestats.PlatformRequestHour, 24)}
	for i := range stats.HourlyRequests {
		stats.HourlyRequests[i].Start = start.Add(time.Duration(i) * time.Hour)
	}

	// One range scan serves both the hourly counts and today's like-for-like token comparison.
	const query = `SELECT CASE WHEN created_at >= $1 AND created_at < $2
		THEN floor(extract(epoch FROM (created_at - $1::timestamptz))/3600)::int ELSE -1 END AS bucket,
		count(*),
		coalesce(sum(tokens) FILTER (WHERE created_at >= $3),0),
		coalesce(sum(tokens) FILTER (WHERE created_at >= $4 AND created_at < $5),0)
	FROM (SELECT created_at, input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens AS tokens
		FROM usage_logs WHERE source='gateway' AND created_at >= least($1::timestamptz,$4::timestamptz) AND created_at < $6) usage
	GROUP BY 1`
	rows, err := r.sql.QueryContext(ctx, query, start, end, midnight, midnight.AddDate(0, 0, -1), now.AddDate(0, 0, -1), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var requests, today, yesterday int64
		if err := rows.Scan(&index, &requests, &today, &yesterday); err != nil {
			return nil, err
		}
		if index >= 0 {
			stats.HourlyRequests[index].Requests = requests
		}
		stats.TodayTokens += today
		stats.YesterdayToNowTokens += yesterday
	}
	return stats, rows.Err()
}
