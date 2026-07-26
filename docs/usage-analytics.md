# Usage Analytics Dashboard

Per-request usage metrics for Kiro-Go's admin panel: which models, clients, API keys, and
accounts are driving traffic, when, how fast, and how often failing. Purely additive — it does
not change any existing counter, endpoint, or API contract.

## What is recorded

Exactly one metadata-only `Record` is written for every completed request on the 3 billable
inference endpoints: `/v1/messages`, `/v1/chat/completions`, `/v1/responses`. `/v1/models`,
`/health`, and admin-panel calls are never recorded.

A `Record` holds only:

| Field | Meaning |
|---|---|
| timestamp, duration | when the request finished, how long it took |
| endpoint, stream, thinking | which route, SSE or not, extended-thinking requested |
| model requested / model resolved | client's `model` string and the alias/thinking-suffix-resolved model actually served |
| account id, API key id, client label | which upstream account served it, which proxy API key was used, a normalized (<=32 char) User-Agent label |
| input/output/cache tokens, credits | token counts and real upstream credits (see "Token honesty" below) |
| status, error class, attempts | outcome bucket (200/401/429/500/503) and how many accounts were tried |

**SECURITY / PRIVACY: metadata only, never content.** No prompt text, no response text, no
`system` prompt, no tool arguments or results — not even truncated. This is enforced by code
review (any field that could hold `Content`/`Text`/`System`/`Messages` data is rejected) and by
an automated regression test (`proxy/usage_privacy_test.go`) that seeds a unique marker string
into a real prompt and asserts it never appears in the raw log or in any admin API response.

## Token honesty

The dashboard labels every input-token value with its source, because not all of them are real:

| Metric | Reality |
|---|---|
| output tokens | **Always estimated locally** — the upstream value is overwritten by a local tokenizer estimate. |
| input tokens | Priority order: derived from `contextUsagePercentage × context window` (approximate) → real upstream `usage.inputTokens` → local estimate. |
| cache tokens | Local simulation only (Claude path only); never reported by upstream. |
| credits | Real, taken directly from the upstream credits event; 0 when upstream sends none. |

## Where data lives

`data/usage/` (a sibling of `data/config.json`, `data/responses/`), created lazily on first
recorded request — an absent directory is never an error, so fresh installs and upgrades behave
identically.

- `data/usage/requests-YYYY-MM-DD.jsonl` — one append-only file per UTC day, one JSON line per
  `Record`. Field names are short (`ts`, `d`, `ep`, `mq`, `m`, `in`, `out`, ...) to keep records
  compact (~150-260 bytes each depending on which optional fields are populated). Capped at 64 MiB
  per day by default (`MaxRawFileBytes`); once a day's file hits the cap, further raw records for
  that day are dropped (a warning is logged once) — this never affects rollups, which are updated
  in-memory as each record is produced, independent of the raw-file cap.
- `data/usage/rollups.json` (+ `.bak`) — an in-memory rollup of hourly/daily aggregates, persisted
  every 5 minutes (only when dirty) and atomically written (temp file + fsync + rename), so a
  crash mid-write never corrupts the primary file; a corrupt primary falls back to `.bak`, and a
  corrupt/missing `.bak` falls back to an empty store rather than failing startup.

## Retention

Configurable via `data/config.json` (no restart required — checked periodically by a background
ticker); defaults if omitted:

| Key | Default | Governs |
|---|---|---|
| `usageAnalytics` | `true` | master on/off switch |
| `usageRetentionRawDays` | `7` | how long `requests-*.jsonl` day-files are kept |
| `usageRetentionHourlyDays` | `7` | how long hourly rollup buckets are kept |
| `usageRetentionDailyDays` | `90` | how long daily rollup buckets are kept |

Defaults are applied at read time, not persisted — an old binary's config.json that predates these
keys is indistinguishable from "never configured" and behaves identically to a fresh install
(verified by `config/usage_defaults_test.go`).

## Disk-size estimate

Raw log: roughly `records/day × ~200 bytes`, bounded above by the 64 MiB/day cap and by
`usageRetentionRawDays` (default 7 days of files). Example: at a sustained 10 requests/minute
(~14,400/day), raw storage is roughly 2.9 MB/day, ~20 MB for the default 7-day raw window — far
below the per-day cap. At 100 req/min the daily raw file approaches but stays under the 64 MiB
cap; heavier traffic should raise `usageRetentionRawDays` down and/or `usageRetentionRawDays`'s
cap up deliberately rather than relying on defaults.

Rollups: bounded independent of raw traffic by a per-dimension cardinality cap (200 distinct
values per bucket, excess folded into an `__other__` row) across a bounded number of hourly (7d ×
24 = 168) and daily (90) buckets — in practice a few hundred KB to low single-digit MB even at high
cardinality, since real deployments rarely have more than a few dozen distinct models/accounts/API
keys.

A 24-hour soak against real production traffic (confirming `data/usage/` size lands within 2x of
this estimate, `dropped == 0`, and dashboard numbers matching `/admin/api/stats` cumulative
counters for the same window) is the operator's responsibility before relying on long-term
retention settings in a specific deployment — this is inherently something no test suite can
simulate.

## How to disable

Set `"usageAnalytics": false` in `data/config.json` and restart. The recorder becomes a no-op
(every `Recorder` method is nil-receiver-safe, so no code path needs to branch on this), the
dashboard tab hides itself, and no new data is written. Existing counters (`Handler.totalRequests`,
per-account/per-key request counts, `/admin/api/stats`, `/admin/api/status`, `/v1/stats`) are
completely unaffected — they existed before this feature and continue to work whether or not
usage analytics is enabled.

There is currently no admin-panel toggle for this key (a Settings-tab UI is a deferred
enhancement, not required for v1) — editing `data/config.json` directly is the supported path.

## How to wipe

Stop the service (or accept a few seconds of "no data" in the dashboard) and delete the directory:

```bash
rm -rf data/usage/
```

It will be recreated lazily and populated from scratch on the next completed request; no other
state (accounts, API keys, config) is affected.

## Upgrade / rollback notes

- `data/config.json` gains 4 new optional keys (`usageAnalytics` + 3 retention days), all
  `omitempty`. An old binary re-writing the config file after an upgrade will silently drop these
  keys (settings revert to defaults on the next start with the new binary) — no data loss, just a
  settings reset.
- Rolling back to a pre-feature binary: the extra keys in `config.json` are simply ignored (Go's
  JSON decoder ignores unknown fields); `data/usage/` becomes inert and can be deleted manually if
  disk space matters.
- `data/usage/` should be treated with the same operational care as `data/config.json` — it holds
  per-request metadata (models, timings, account and API key ids), not raw secrets, but it is still
  data about how the proxy and its keys are used.
