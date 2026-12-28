---
name: wcl-data
description: Retrieve Warcraft Logs (WCL) Retail raid evidence from a report URL or code. Use for fight and player selection, death timelines, and bounded damage, cast or debuff queries.
---

# WCL evidence

Use a public or unlisted Retail raid report and a completed boss attempt. Private reports, Classic, Mythic+ and full exports are unsupported. Use `wcl-rankings` for ranking candidates.

## Choose one starting command

Resolve the physical directory containing this `SKILL.md` (follow symlinks first). Set `WOW` to the absolute path of `../../build/wow` from that directory. If it is missing or not executable, stop and point to the checkout’s `README.md` installation steps. Set `REPORT` to the code or quoted official HTTPS report URL (bare, www or cn warcraftlogs.com). Copy an explicit numeric `fight=` into `--fight-id`; the CLI ignores URL query parameters and fragments. Replace sample IDs and times with the selected values.

Use privately configured `WCL_CLIENT_ID` and `WCL_CLIENT_SECRET`, or `WCL_ID` and `WCL_SECRET` when both primary variables are absent. If missing, ask for private configuration, not the values.

- **Unknown attempt or player:** run `"$WOW" wcl index "$REPORT"`. Resolve `attempts[].participants` by report-local ID. Disclose how you selected “last wipe”; ask if names or attempts remain ambiguous. Skip this call when IDs and scope are known.
- **Player specialization or role:** run `"$WOW" wcl participants "$REPORT" --fight-id 13`. Add `--expected-revision` with the revision from a prior index when available. Match by `actor_id` and check `warnings` and `specs[]`; `spec` is only the first entry when multiple specs are listed.
- **Damage, cast or aura:** query the smallest relevant report-relative interval. For damage done use `source`; for damage taken use `target`. A damage-done URL does not select a CLI filter. Do not substitute a death review for a damage question.

```bash
"$WOW" wcl events "$REPORT" --fight-id 13 --start-ms 4346423 --end-ms 4361423 \
  --event-type damage --actor-id 8 --actor-role source --limit 100
```

Optional filters are ANDed: one `--spell-id`, one `--event-type` (`damage`, `cast`, `applydebuff`, `removedebuff`) and one participant. Role defaults to `either`; pets are separate. Use `--expected-revision` when following a prior index. Spell/type narrow the upstream query; actor filtering is local. Bounds are closed, clipped to the attempt, rounded outward upstream and checked exactly locally.

- **Who died or which death?** Run `"$WOW" wcl deaths "$REPORT" --fight-id 13`. The attempt-wide list numbers eligible deaths from 1 per player after excluding explicit `feign=true`. Missing flags remain eligible, not confirmed false.
- **One player's death:** call `death-window` directly with fight and actor. When selecting from prior results, pass all three guards below from the same candidate: ordinal, report revision and timestamp. Never substitute a different candidate on mismatch.

```bash
"$WOW" wcl death-window "$REPORT" --fight-id 13 --actor-id 8 \
  --death 1 --expected-revision 17 --expected-death-timestamp 4356423
```

- **Several known players:** use one Go batch instead of one process per player. It shares the death search, merges overlapping windows and fetches independent groups concurrently. Include `--spells` only for zhCN names of displayed events; omit it for a build-specific lookup. Check every `windows[]` status in input order.

```bash
"$WOW" wcl analyze "$REPORT" --fight-id 13 --actors 1,5,11,6 --spells
```

Both window commands default to `--before-ms 10000 --after-ms 5000`. They retrieve all actors in the window and retain the selected participant as source or target. Raw events can contain feigns; use `death_classification` for counts.

## Decide from JSON, not exit code alone

Parse stdout even on exit 1 (`error` or `degraded`). Exit 0 can still require a selection.

| Result | Next action |
| --- | --- |
| `ok` | Check scope, completeness and display below. Zero matches apply only to the queried scope. |
| `needs_selection` | Show the participant's candidates, obtain a selection and run the guarded single window. |
| `no_death` | Report no eligible death, not absence of damage. No event window was selected. |
| `degraded` batch | Keep valid windows. Check `localization.error`; use original names or IDs. |
| `error` | Branch on the `error` code, not the human-readable `message`. Re-establish selection on `revision_changed` or `invalid_selection`; stop on `rate_limited`. Do not publish partial evidence or loop retries. |

- Successful WCL results have `error: null` and `applicability.branch: "retail"` (inside each window for batches). Compare `identity.report_revision` before joining results. Use report-relative milliseconds; add `source.report_start_unix_ms` only for wall time. Cite report, revision, fight, actor, actual range and filters.
- Check `coverage.query_complete` for the requested stream, not the index. `display.matched` counts all matches; `returned` is the displayed subset. If `truncated`, increase `--limit` before computing totals or inspecting the full sequence. Smaller limits do not reduce pagination. Never label a partial sum as total damage or DPS.
- For merged or cached ranges, pagination covers `retrieved_range_ms` when present. The selected interval remains `actual_window_ms` or `query.actual_range_ms`. Only `whole_attempt_events=true` indicates full unfiltered attempt coverage.
- Preserve raw events, unknown actor warnings and timestamps. Use positive `abilityGameID` for spell names; `sourceID` and `targetID` are report-local. Separate observed events from mechanic interpretations and fault.

## Runtime

Go rechecks the live revision and caches raw data privately. Use `--no-cache` for sensitive reports, `--cache-dir DIR` for isolation and `--stats` on stderr only when diagnosing performance. Do not expose cache contents. OAuth tokens stay in memory.
