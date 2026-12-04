package usagestats

import "time"

// PlatformDashboard contains only aggregates suitable for signed-in users.
type PlatformDashboard struct {
	PlatformHistory
	PlatformLive
}

type PlatformUsageDay struct {
	Date   string `json:"date"`
	Tokens int64  `json:"tokens"`
}

type PlatformModelUsage struct {
	Family   string `json:"family"`
	Requests int64  `json:"requests"`
}

type PlatformHistory struct {
	Days               []PlatformUsageDay   `json:"days"`
	PreviousWeekTokens int64                `json:"previous_week_tokens"`
	MonthTokens        int64                `json:"month_tokens"`
	MonthRequests      int64                `json:"month_requests"`
	ActiveUsers        int64                `json:"active_users"`
	MeanFirstTokenMS   *float64             `json:"mean_first_token_ms"`
	Models             []PlatformModelUsage `json:"models"`
}

type PlatformLive struct {
	AsOf                 time.Time `json:"as_of"`
	TodayTokens          int64     `json:"today_tokens"`
	YesterdayToNowTokens int64     `json:"yesterday_to_now_tokens"`
	// Chronological, non-overlapping five-second averages over the last two minutes.
	RequestsPerSecond []float64 `json:"requests_per_second"`
}
