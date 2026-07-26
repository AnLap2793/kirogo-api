package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestGetUsageConfigDefaultsOnFreshInstall is the rollout-sanity test for the
// plan's "ship with usageAnalytics defaulting to true" decision: a brand new
// config.json (no usageAnalytics/usageRetention* keys present at all, exactly
// what Init() produces for a fresh install) must resolve to Enabled=true with
// the documented 7d/7d/90d retention defaults.
func TestGetUsageConfigDefaultsOnFreshInstall(t *testing.T) {
	if err := Init(filepath.Join(t.TempDir(), "config.json")); err != nil {
		t.Fatalf("init config: %v", err)
	}

	got := GetUsageConfig()
	if !got.Enabled {
		t.Fatalf("expected usage analytics enabled by default on a fresh install, got %+v", got)
	}
	if got.RetentionRawDays != 7 || got.RetentionHourlyDays != 7 || got.RetentionDailyDays != 90 {
		t.Fatalf("expected default retention 7/7/90, got raw=%d hourly=%d daily=%d",
			got.RetentionRawDays, got.RetentionHourlyDays, got.RetentionDailyDays)
	}
}

// TestGetUsageConfigDefaultsWhenUpgradingFromOldConfigFile is the "upgrading
// an existing deployment" rollout scenario: an old binary's config.json on
// disk predates the usageAnalytics/usageRetention* keys entirely (they were
// never written because the old binary didn't know about them). Loading that
// file with the current binary must not error and must apply the same
// enabled-by-default/7-7-90 defaults as a fresh install — the absence of the
// keys is indistinguishable from "never configured", by design (see
// GetUsageConfig's doc comment: defaults are applied at read time, not
// persisted, so this needs no migration step).
func TestGetUsageConfigDefaultsWhenUpgradingFromOldConfigFile(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	// Minimal pre-usage-analytics config.json: only the fields an old binary
	// would have written. No usageAnalytics/usageRetention* keys at all.
	oldConfigJSON := `{
		"accounts": [],
		"apiKeys": [],
		"adminPassword": "changeme"
	}`
	if err := os.WriteFile(cfgFile, []byte(oldConfigJSON), 0600); err != nil {
		t.Fatalf("seed old-style config file: %v", err)
	}

	if err := Init(cfgFile); err != nil {
		t.Fatalf("init config from pre-existing old-style file: %v", err)
	}

	got := GetUsageConfig()
	if !got.Enabled {
		t.Fatalf("expected usage analytics enabled by default when upgrading from an old config file, got %+v", got)
	}
	if got.RetentionRawDays != 7 || got.RetentionHourlyDays != 7 || got.RetentionDailyDays != 90 {
		t.Fatalf("expected default retention 7/7/90 on upgrade, got raw=%d hourly=%d daily=%d",
			got.RetentionRawDays, got.RetentionHourlyDays, got.RetentionDailyDays)
	}
}

// TestGetUsageConfigHonorsExplicitDisable covers the fast-disable rollback
// path documented in the plan ("set usageAnalytics: false in data/config.json
// and restart — recorder becomes a no-op"): an explicit `"usageAnalytics":
// false` on disk must be honored (not overridden by the enabled-by-default
// fallback). There is deliberately no admin-API setter for this key yet (a
// Settings-tab UI is explicitly deferred per the plan), so the only supported
// way to set it today is a direct config.json edit, which this test exercises.
func TestGetUsageConfigHonorsExplicitDisable(t *testing.T) {
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	disabledConfigJSON := `{"accounts": [], "apiKeys": [], "usageAnalytics": false}`
	if err := os.WriteFile(cfgFile, []byte(disabledConfigJSON), 0600); err != nil {
		t.Fatalf("seed config file with usageAnalytics=false: %v", err)
	}

	if err := Init(cfgFile); err != nil {
		t.Fatalf("init config: %v", err)
	}

	if got := GetUsageConfig(); got.Enabled {
		t.Fatalf("expected usage analytics disabled after explicit opt-out, got %+v", got)
	}
}
