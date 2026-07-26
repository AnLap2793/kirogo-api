package proxy

import (
	"strings"
	"testing"
	"time"

	"kiro-go/usage"
)

// TestSuccessTruncatesModelFields covers m2 (ModelReq is unbounded
// attacker-controlled text): both the client-requested model (ModelReq) and
// the resolved model (Model) must be bounded to maxModelFieldBytes at
// record-build time so a hostile `model` string can't blow up a JSONL line.
func TestSuccessTruncatesModelFields(t *testing.T) {
	longReq := strings.Repeat("a", maxModelFieldBytes+50)
	longResolved := strings.Repeat("b", maxModelFieldBytes+50)

	meta := &reqMeta{Start: time.Now(), Endpoint: usage.EndpointMessages, ModelReq: longReq}
	rec := meta.success(successFields{Model: longResolved, Attempts: 1})

	if len(rec.ModelReq) != maxModelFieldBytes {
		t.Fatalf("expected ModelReq truncated to %d bytes, got %d", maxModelFieldBytes, len(rec.ModelReq))
	}
	if rec.ModelReq != longReq[:maxModelFieldBytes] {
		t.Fatalf("ModelReq truncation dropped wrong suffix")
	}
	if len(rec.Model) != maxModelFieldBytes {
		t.Fatalf("expected Model truncated to %d bytes, got %d", maxModelFieldBytes, len(rec.Model))
	}
}

// TestFailureTruncatesModelFields mirrors TestSuccessTruncatesModelFields for
// the failure() builder, and also covers a request short enough that no
// truncation should occur (no off-by-one on the boundary).
func TestFailureTruncatesModelFields(t *testing.T) {
	longReq := strings.Repeat("c", maxModelFieldBytes*2)
	shortResolved := "claude-sonnet-4.5"

	meta := &reqMeta{Start: time.Now(), Endpoint: usage.EndpointChat, ModelReq: longReq}
	rec := meta.failure(failureFields{Model: shortResolved, Status: 500, ErrClass: usage.ErrClassInternal, Attempts: 2})

	if len(rec.ModelReq) != maxModelFieldBytes {
		t.Fatalf("expected ModelReq truncated to %d bytes, got %d", maxModelFieldBytes, len(rec.ModelReq))
	}
	if rec.Model != shortResolved {
		t.Fatalf("expected short Model left untouched, got %q", rec.Model)
	}
}

// TestSuccessPopulatesAttempts covers O2/the "Attempts on success" fix:
// successFields.Attempts must flow through to the Record so a request that
// only succeeded after account failover isn't misreported as zero retries.
func TestSuccessPopulatesAttempts(t *testing.T) {
	meta := &reqMeta{Start: time.Now(), Endpoint: usage.EndpointMessages, ModelReq: "m"}
	rec := meta.success(successFields{Model: "m", Attempts: 3})

	if rec.Attempts != 3 {
		t.Fatalf("expected Attempts=3, got %d", rec.Attempts)
	}
}

// TestClampAttemptsCapsAtInt8Max ensures a pathological/future Attempts value
// can never overflow int8 (m6/O6 defense-in-depth: today's callers only ever
// pass up to maxAccountRetryAttempts=3, but the cast must stay safe on its own).
func TestClampAttemptsCapsAtInt8Max(t *testing.T) {
	if got := clampAttempts(1000); got != maxAttemptsRecorded {
		t.Fatalf("expected clamp to %d, got %d", maxAttemptsRecorded, got)
	}
	if got := clampAttempts(-5); got != 0 {
		t.Fatalf("expected negative Attempts clamped to 0, got %d", got)
	}
	if got := clampAttempts(2); got != 2 {
		t.Fatalf("expected in-range Attempts passed through unchanged, got %d", got)
	}
}

// TestTruncateModelFieldBoundary exercises the exact-length and one-over
// boundary directly, since the two record-builder tests above only cover
// well-over-the-limit inputs.
func TestTruncateModelFieldBoundary(t *testing.T) {
	exact := strings.Repeat("x", maxModelFieldBytes)
	if got := truncateModelField(exact); got != exact {
		t.Fatalf("expected exact-length string unchanged, got len %d", len(got))
	}
	oneOver := exact + "y"
	if got := truncateModelField(oneOver); got != exact {
		t.Fatalf("expected one-over-length string truncated to exact, got %q", got)
	}
}
