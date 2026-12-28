---
name: wcl-rankings
description: Retrieve Warcraft Logs (WCL) Retail raid encounter character rankings to discover same-class/same-spec reference candidates for comparison.
---

# WCL character rankings

Use privately configured `WCL_CLIENT_ID` and `WCL_CLIENT_SECRET`, or `WCL_ID` and `WCL_SECRET` when both primary variables are absent. If missing, ask for private configuration, not the values.

Follow symlinks to the physical directory containing this `SKILL.md`. Set `WOW` to the absolute path of `../../build/wow` from that directory. If it is missing or not executable, stop and point to the checkout's `README.md` installation steps.

## Compare a user's report

Reuse matching evidence or use `wcl-data` to resolve the selected attempt (`index`) and player (`participants`). Use the attempt's `encounter_id`, `difficulty_id` and duration (`end_ms - start_ms`), plus the player's `class` and `spec`. Ask if the spec is missing or ambiguous. A wipe duration is not a kill time.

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
- `--duration-min-ms` / `--duration-max-ms`: local bounds on this page only. If no candidates match, check `pagination.has_more_pages` before concluding none exist.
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
- `rank_index` is the 1-based position on the upstream page before local duration filtering, not a global rank.
- `report_accessible: true` means the entry has a usable report code and fight ID, not verified access. For selected candidates, use `wcl-data` with `report.code` and `report.fight_id` to resolve each report's own actor IDs and time bounds before querying events.
- Always disclose kill-duration gaps, partition/patch differences, external buffs (e.g., Power Infusion), metric choice (`dps` vs `bossdps`), and inaccessible/anonymous candidates when presenting comparisons.

Check `cache.hit` and `cache.fetched_at_unix_ms` when freshness matters.
