package usage

import (
	"testing"
	"time"
)

func TestNormalizeRetentionAppliesDefaultsOnlyToNonPositive(t *testing.T) {
	raw, hourly, daily := normalizeRetention(0, -1, 30)
	if raw != defaultRawRetentionDays || hourly != defaultHourlyRetentionDays || daily != 30 {
		t.Fatalf("expected (%d,%d,30), got (%d,%d,%d)", defaultRawRetentionDays, defaultHourlyRetentionDays, raw, hourly, daily)
	}

	raw, hourly, daily = normalizeRetention(3, 4, 5)
	if raw != 3 || hourly != 4 || daily != 5 {
		t.Fatalf("expected explicit values to pass through unchanged, got (%d,%d,%d)", raw, hourly, daily)
	}
}

func TestRawCutoffDayFormatsAsUTCDate(t *testing.T) {
	now := time.Date(2026, 1, 10, 3, 0, 0, 0, time.UTC)
	if got := rawCutoffDay(now, 7); got != "2026-01-03" {
		t.Fatalf("expected 2026-01-03, got %s", got)
	}
	if got := rawCutoffDay(now, 0); got != "2026-01-10" {
		t.Fatalf("expected same-day cutoff for 0 retention days, got %s", got)
	}
}
