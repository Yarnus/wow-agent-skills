---
name: wow-mechanics
description: Explain Retail Heroic Ula'tek (乌拉特克) mechanics, distinguish sourced facts from strategy, or select candidate Spell IDs for a Warcraft Logs investigation.
---

# Heroic Ula'tek mechanics

Confirm the boss, branch and difficulty from the request or existing attempt evidence. Ask only for missing or ambiguous identity; a boss ordinal alone is insufficient. Other encounters and difficulties are unsupported. A report, credentials and network are unnecessary for the reviewed snapshot.

Resolve `WOW` to the absolute path of the trusted checkout's `../../build/wow` relative to this file. With unknown version, run:

```bash
"$WOW" mechanics query ulatek --branch retail --difficulty heroic
```

Add **one** of `--build X.Y.Z.N` or `--patch X.Y[.Z]` only if known. Do not substitute the snapshot build to suppress a warning. Parse JSON even on exit 1.

| Status / error | What to do |
| --- | --- |
| `ok` | Exact reviewed snapshot match (12.1.0.69587). This does not confirm current hotfixes. |
| `degraded` / `context_unknown` | Expected without a version. Use historical facts and disclose unknown applicability; no retry. |
| `degraded` / `patch_applicability_unknown` | Patch only or different build. Keep the source build distinct from the request. |
| `degraded` / `source_verification_failed` | Inspect `sources`, `conflicts` and claim verification. Retain historical facts as such, not freshly verified claims. |
| `error` | Correct invalid context or explain unsupported scope. Do not infer missing mechanics. |

## Answer from the evidence

- Cite `mechanics[].fact`, its source IDs, row locators and `scope.difficulty_basis`. Distinguish direct difficulty associations from parent or unknown inheritance. Wago hosts Blizzard game data; it is not a live tuning guarantee.
- Attribute `secondary_guide` advice separately from `author_recommendation`. Icy Veins strategy has unknown exact build applicability.
- Check `knowledge_gaps`. Coverage is limited to Spectral Coils/Soul Constrictor, Poisonous Bite, Petrifying Sting, Falling Debris, Virulent Spit and Serpent's Bite / Volatile Purge, including child effects. Falling Debris and Virulent Spit have uncertain journal difficulty inheritance. Mythic-only Purge effects, full phase coverage and encounter timers are outside scope.
- Treat `signals` as candidate mappings, never verified detection rules. Keep Purge impact, periodic damage and aura variants separate by Spell ID even if names coincide.

## Only when the question needs more evidence

- **Report comparison:** reuse matching WCL evidence or use `wcl-data` for a bounded event range. Resolve attempts with `index` only when needed. WCL Heroic ID 4 is not game-data difficulty ID 15. Keep journal, dungeon encounter, WCL encounter and report-local IDs distinct. Compare observed `abilityGameID`, event type, actor role and timestamps. Missing events outside coverage cannot be ruled out.
- **Chinese names:** use `wow-localization` once for observed IDs not already annotated. Preserve the original evidence.
- **Fresh source check:** add `--verify-sources` only when needed. Go requests three Wago tables and one guide concurrently (120-second timeout each). It compares selected rows and passages, not entire sources. A missing row can coexist with changed rows in `conflicts`. `source_matched` does not validate event detection or update the snapshot.

Separate observations, source claims and hypotheses. Damage alone does not establish correct soaking, defensive use or avoidability. Aura removal alone does not prove a dispel; a death does not establish fault.

Without the binary, replace `"$WOW" mechanics` with `python3 /absolute/path/to/wow-mechanics/scripts/wow_mechanics.py` (Python 3.11+, copied with its references). Source checks run sequentially there. Python syntax errors exit 2.
