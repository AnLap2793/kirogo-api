package usage

import "time"

const (
	// defaultRawRetentionDays/HourlyRetentionDays/DailyRetentionDays mirror
	// config.GetUsageConfig()'s defaults (7/7/90). Recorder applies them
	// itself so it behaves correctly even when Options omits retention
	// (e.g. proxy.NewHandler was written against phase 01 and does not yet
	// pass these through explicitly).
	defaultRawRetentionDays    = 7
	defaultHourlyRetentionDays = 7
	defaultDailyRetentionDays  = 90
)

// normalizeRetention applies the defaults above to any non-positive value,
// so callers (Recorder.New) never have to special-case "unset".
func normalizeRetention(rawDays, hourlyDays, dailyDays int) (raw, hourly, daily int) {
	raw, hourly, daily = rawDays, hourlyDays, dailyDays
	if raw <= 0 {
		raw = defaultRawRetentionDays
	}
	if hourly <= 0 {
		hourly = defaultHourlyRetentionDays
	}
	if daily <= 0 {
		daily = defaultDailyRetentionDays
	}
	return raw, hourly, daily
}

// rawCutoffDay returns the UTC "2006-01-02" day string below which raw JSONL
// day files should be purged, given now and the configured raw retention.
func rawCutoffDay(now time.Time, rawDays int) string {
	return now.UTC().AddDate(0, 0, -rawDays).Format("2006-01-02")
}
