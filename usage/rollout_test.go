package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestNewOnFreshInstallDirDoesNotExistYet is the rollout-sanity test for the
// plan's "fresh installs and upgrades behave identically: data/usage/ is
// created lazily on first record; an absent directory is never an error"
// claim. It simulates the realistic upgrade scenario: a "data/" parent exists
// (an existing deployment) but "data/usage/" itself has never been created,
// because the analytics feature is new. New() must construct successfully
// with no error/panic, must not eagerly create the directory, and a
// subsequent Record()+Close() must lazily create it and persist exactly one
// record.
func TestNewOnFreshInstallDirDoesNotExistYet(t *testing.T) {
	dataDir := t.TempDir() // stands in for an existing deployment's "data/"
	usageDir := filepath.Join(dataDir, "usage")

	if _, err := os.Stat(usageDir); !os.IsNotExist(err) {
		t.Fatalf("test setup invariant broken: usage dir must not exist yet, stat err=%v", err)
	}

	rec := New(Options{Dir: usageDir, Enabled: true, FlushInterval: time.Hour})
	if rec == nil {
		t.Fatal("expected non-nil Recorder even though Options.Dir does not exist on disk")
	}

	// Lazy creation: constructing the Recorder alone (before any Record call)
	// must not touch disk. LoadStore(usageDir, ...) tolerates a missing dir
	// exactly like a missing rollups.json (see TestLoadStoreMissingFileStartsEmpty).
	if _, err := os.Stat(usageDir); !os.IsNotExist(err) {
		t.Fatalf("expected usage dir to remain absent until the first write, stat err=%v", err)
	}

	rec.Record(Record{
		TS: time.Now().Unix(), DurMs: 12, Endpoint: EndpointMessages,
		ModelReq: "claude-sonnet-4.5", Model: "claude-sonnet-4.5",
		InTokens: 5, OutTokens: 5, InSource: InSourceUpstream, Status: 200,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rec.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if rec.Dropped() != 0 {
		t.Fatalf("expected 0 dropped records, got %d", rec.Dropped())
	}

	info, err := os.Stat(usageDir)
	if err != nil {
		t.Fatalf("expected usage dir to be lazily created after the first record, stat err=%v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %s to be a directory", usageDir)
	}

	entries, err := os.ReadDir(usageDir)
	if err != nil {
		t.Fatalf("read usage dir: %v", err)
	}
	foundRawFile := false
	for _, e := range entries {
		if !e.IsDir() && len(e.Name()) > len("requests-") && e.Name()[:len("requests-")] == "requests-" {
			foundRawFile = true
		}
	}
	if !foundRawFile {
		t.Fatalf("expected a requests-*.jsonl file to exist after Close, got entries=%v", entries)
	}
}

// TestNewDisabledIsNoopEvenWhenDirIsAbsent covers the config-off variant of
// the same rollout scenario: usageAnalytics explicitly false (or, more
// realistically, an old binary that never learned the key) must still return
// a nil Recorder without touching disk at all, matching the "recorder becomes
// a no-op" fast-disable path documented in the plan's rollback section.
func TestNewDisabledIsNoopEvenWhenDirIsAbsent(t *testing.T) {
	usageDir := filepath.Join(t.TempDir(), "usage")

	rec := New(Options{Dir: usageDir, Enabled: false})
	if rec != nil {
		t.Fatalf("expected nil Recorder when Enabled=false, got %#v", rec)
	}
	if _, err := os.Stat(usageDir); !os.IsNotExist(err) {
		t.Fatalf("expected disabled recorder to never create its directory, stat err=%v", err)
	}
}
