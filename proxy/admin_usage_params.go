package proxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"kiro-go/usage"
)

// Window/limit bounds for the /admin/api/usage/* endpoints. See the phase-03
// implementation report for the frozen JSON contract these handlers produce.
const (
	defaultWindowSeconds = 24 * 3600      // default lookback when from/to are omitted
	maxWindowSeconds     = 92 * 24 * 3600 // hard cap on to-from, matches ~daily retention default
	autoGranWeekSeconds  = 7 * 24 * 3600  // granularity=auto threshold: <=7d -> hour, else day

	defaultBreakdownLimit = 20
	maxBreakdownLimit     = 100

	defaultRequestsLimit = 50
	maxRequestsLimit     = 200
	maxRequestsOffset    = 100000 // bounds worst-case scan/allocation for a single admin page

	// maxTimeSeriesPoints defensively bounds usage.TimeSeries's own
	// unbounded zero-fill allocation ((To-From)/step+1 points, computed
	// while holding the rollup Store's RLock — phase-02 review finding M4).
	// parseRange's maxWindowSeconds cap already keeps hourly windows at
	// <=2209 points (92d*24h+1) in practice, but this is a second,
	// independent line of defense in the handler itself: if the requested
	// hour-granularity window would exceed this many points, silently serve
	// "day" instead (mirrors usage.TimeSeries's own retention-based
	// downgrade, just for a different reason).
	maxTimeSeriesPoints = 2500
)

// validBreakdownDims whitelists the "by" query param. "client" is
// deliberately absent: phase 02 did not add a ByClient rollup map (see its
// implementation report's Deviations #4), so there is nothing to break down
// by client here.
var validBreakdownDims = map[string]bool{
	"model": true, "account": true, "apikey": true, "endpoint": true, "status": true,
}

// usageError writes a {"error": msg} JSON body with the given status. Local
// to this file (no repo-wide writeJSON/writeError helper exists) so the
// 3-line encode idiom used elsewhere in proxy/ isn't repeated 8 times here.
func usageError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// usageDisabled writes the feature-flag-off short-circuit body every
// /usage/* endpoint returns identically: 200 {"enabled": false}, so the
// dashboard can hide the tab without treating a disabled recorder as an
// error.
func usageDisabled(w http.ResponseWriter) {
	json.NewEncoder(w).Encode(map[string]bool{"enabled": false})
}

// parseRange parses/validates/clamps the from/to query params shared by all
// four endpoints. Missing from/to default to the trailing 24h window.
// from > to is a validation error (400); a window wider than
// maxWindowSeconds is silently clamped (from is pulled forward), not an
// error, per the phase file's success criteria. Gran defaults to "day" —
// correct for Summary/Breakdown, which only care about a window's totals and
// must stay valid across the full daily retention horizon; TimeSeries
// overrides Gran itself via parseGranularity.
func parseRange(r *http.Request) (usage.Range, error) {
	q := r.URL.Query()
	now := time.Now().Unix()
	from, to := now-defaultWindowSeconds, now

	if v := q.Get("from"); v != "" {
		p, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return usage.Range{}, fmt.Errorf("invalid from")
		}
		from = p
	}
	if v := q.Get("to"); v != "" {
		p, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return usage.Range{}, fmt.Errorf("invalid to")
		}
		to = p
	}
	if from > to {
		return usage.Range{}, fmt.Errorf("from must not be after to")
	}
	if to-from > maxWindowSeconds {
		from = to - maxWindowSeconds
	}
	return usage.Range{From: from, To: to, Gran: "day"}, nil
}

// alignToWholeDaysUTC expands [from, to] to the smallest whole number of
// UTC-day-aligned buckets that contains it: fromAligned = start of from's
// UTC day, toAligned = fromAligned + N*86400 - 1 for the smallest N covering
// to. This gives exactly the "To = From + N*step - 1" convention usage.
// Summary's previous-period math requires (see admin_usage.go's L1 comment
// at its call site) — duplicated in miniature from usage/rollup.go's
// unexported dayStart rather than exporting it, since this is proxy-layer
// wire-contract logic, not query-layer semantics.
func alignToWholeDaysUTC(from, to int64) (int64, int64) {
	const day = 86400
	alignedFrom := utcDayStartUnix(from)
	days := (to-alignedFrom)/day + 1
	if days < 1 {
		days = 1
	}
	return alignedFrom, alignedFrom + days*day - 1
}

func utcDayStartUnix(ts int64) int64 {
	t := time.Unix(ts, 0).UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Unix()
}

// parseGranularity resolves the timeseries-only granularity param against
// the already-parsed range: "auto" (default) picks "hour" for a window
// <=7 days, else "day"; explicit "hour"/"day" pass through; anything else is
// a 400.
func parseGranularity(r *http.Request, rg usage.Range) (string, error) {
	switch v := r.URL.Query().Get("granularity"); v {
	case "", "auto":
		if rg.To-rg.From <= autoGranWeekSeconds {
			return "hour", nil
		}
		return "day", nil
	case "hour", "day":
		return v, nil
	default:
		return "", fmt.Errorf("invalid granularity")
	}
}

// parseIntParam reads name from q as an int, defaulting to def when absent,
// clamping (not erroring) into [min, max], and erroring only on a
// non-numeric value.
func parseIntParam(q url.Values, name string, def, min, max int) (int, error) {
	v := q.Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s", name)
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n, nil
}

// filterByMinDuration keeps only records with DurMs >= min, preserving order.
func filterByMinDuration(records []usage.Record, min int32) []usage.Record {
	out := make([]usage.Record, 0, len(records))
	for _, rec := range records {
		if rec.DurMs >= min {
			out = append(out, rec)
		}
	}
	return out
}

// pageSlice returns records[offset:offset+limit], clamped to records' bounds.
func pageSlice(records []usage.Record, offset, limit int) []usage.Record {
	if offset >= len(records) {
		return nil
	}
	end := offset + limit
	if end > len(records) {
		end = len(records)
	}
	return records[offset:end]
}
