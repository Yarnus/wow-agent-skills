---
name: wcl-rankings
description: Retrieve Warcraft Logs (WCL) Retail raid encounter character rankings to discover same-class/same-spec reference candidates for comparison.
---

# WCL character rankings

Use privately configured `WCL_CLIENT_ID` and `WCL_CLIENT_SECRET`, or `WCL_ID` and `WCL_SECRET` when both primary variables are absent. If missing, ask for private configuration, not the values.

Resolve `WOW` to the absolute path of the trusted checkout's `../../build/wow` relative to this file. If it is missing or not executable, stop and point to the checkout's `README.md` installation steps.

## Find inputs from a report first (when comparing a user's log)

Do not guess or fabricate a missing specialization. When starting from a report URL or code:

1. Run `"$WOW" wcl index "$REPORT"` to get `encounter_id`, `difficulty_id`, and attempt duration (`end_ms - start_ms`).
2. Run `"$WOW" wcl participants "$REPORT" --fight-id 13` to resolve the player's `class`, `spec` (`specs[]`), `role`, and `item_level`. Ask the user if `spec` is missing or ambiguous (e.g. multiple specs listed).

## Query rankings

```bash
"$WOW" wcl rankings \
  --encounter-id 3009 \
  --difficulty 4 \
  --class Mage \
  --spec Frost \
  --metric dps \
  --duration-min-ms 240000 \
  --duration-max-ms 360000 \
  --limit 10
```

Required flags: `--encounter-id`, `--difficulty`, `--class`, `--spec`.

Optional flags:
- `--metric`: `dps` (default), `hps`, or `bossdps`. Use `bossdps` to reduce cleave/add-padding bias.
- `--partition`: positive WCL partition ID (omit for current default partition).
- `--page`: 1-based ranking page (default `1`).
- `--duration-min-ms` / `--duration-max-ms`: local kill-duration bounds in ms to exclude extreme rush or slow kills.
- `--include-combatant-info`: include `combatant_info` (`talents` and `gear`) when comparing builds.
- `--limit`: display cap (default `10`).
- `--refresh`: bypass the 30-minute TTL cache and fetch fresh data.
- `--no-cache` / `--cache-dir DIR` / `--stats`: same cache and timing flags as `wcl-data`.

## Decide from JSON, not exit code alone

| Result | Next action |
| --- | --- |
| `ok` | Inspect `display` (`matched`, `returned`, `truncated`), `pagination.has_more_pages`, `cache`, `warnings`, and `candidates[]`. |
| `error` | Branch on `error` code: stop on `rate_limited`; fix parameters on `invalid_selection` or `invalid_input`; report `upstream_error` or `malformed_upstream_data`. |

- Ranking entries are **candidates**, not automatically qualified benchmarks (`coverage.qualified_reference_samples: false`).
- Check `report_accessible` before following a candidate into `wcl-data`. Entries with missing or anonymous report anchors have `report_accessible: false` and `report: null`.
- Always disclose kill-duration gaps, partition/patch differences, external buffs (e.g., Power Infusion), metric choice (`dps` vs `bossdps`), and inaccessible/anonymous candidates when presenting comparisons.

## Composition workflow

1. Use `wcl index` + `wcl participants` on the user's report to determine `encounter_id`, `difficulty_id`, target duration, `class`, and `spec`.
2. Use `wcl rankings` with a duration range around the user's kill time to select 1–3 accessible candidates.
3. Pass each selected candidate's `report.code` and `report.fight_id` to `wcl-data` (`events`) to inspect specific divergent windows.
4. Use `wow-localization` to translate displayed positive `abilityGameID` values into zhCN names.

## Runtime

Rankings are cached separately from revision-pinned report snapshots in `wcl.db` (`ranking_snapshots`, 30-minute TTL). Check `cache.hit` and `cache.fetched_at_unix_ms` when freshness matters. OAuth tokens stay in memory.
