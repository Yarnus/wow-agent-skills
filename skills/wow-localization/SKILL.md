---
name: wow-localization
description: Look up zhCN game-data names for WoW Spell IDs, including auras and Warcraft Logs abilityGameID values. Use for batch Chinese names, not NPCs or mechanic identification.
---

# Spell names

1. Reuse `localization.results` from `wcl analyze --spells` if its scope and build fit. Otherwise collect distinct positive game Spell IDs from displayed `events[].abilityGameID`, including nested `windows[]`. Skip empty input. Report-local actor IDs and NPC IDs are different namespaces.
2. Resolve the physical directory containing this `SKILL.md` (follow symlinks first). Set `WOW` to the absolute path of `../../build/wow` from that directory. If it is missing or not executable, stop and point to the checkout’s `README.md` installation steps. Run **one** batch, positional IDs before flags. No WCL credentials or report are needed.

```bash
"$WOW" spells 17 116
```

To retain original names, use a nonempty JSON array instead of positional IDs. Use `--input FILE` or stdin:

```bash
printf '%s\n' '[{"spell_id":17,"original_name":"Power Word: Shield"},{"spell_id":116}]' \
  | "$WOW" spells --input -
```

Only `spell_id` (positive integer) and optional `original_name` (string) are accepted. Order and duplicates are preserved. Add `--build X.Y.Z.N` only for a known requested build. A WCL report does not establish one.

## Interpret and join

Parse stdout even on exit 1. Check `status`, `error` and **each** result's `match_status` and `build_status`. Join by ID for display without rewriting events, revision, timestamps or coverage.

| Match | Display |
| --- | --- |
| `matched` | Use the exact `localized_name` plus ID. A zhCN record may contain English or internal text. |
| `missing` or `ambiguous` | Use `display_name` (original name, then ID). Missing is snapshot-relative; ambiguous means conflicting names. Both can occur with exit 0. |
| `upstream_error` | Data unavailable, not a missing ID. Retain the original name or ID and continue unrelated analysis. |

- `matched` build means the requested build matches the Wago Tools SpellName attachment. `mismatch` requires a warning and the actual build. `not_requested` or `unknown` establishes no report or current Retail applicability; the default source may be a test build.
- `degraded` can retain usable names after a mismatch, refresh failure (`cache_status=fallback`) or write failure. `error` means invalid input or no usable data. Correct bad input; never invent translations or retry upstream failures in a loop.

## Cache

Use `--refresh` only when new data is needed. Cache hits do not check freshness. Default and requested builds have separate snapshots under `~/.cache/wow-localization` or `--cache-dir DIR`. The CLI can import a validated legacy snapshot once. Refreshes update only SQLite.
