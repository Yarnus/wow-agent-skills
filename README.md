# wow-agent-skills

Four World of Warcraft skills for agents, backed by one Go executable. Use them independently or combine report evidence, rankings candidates, encounter knowledge and Chinese spell names. Start with [AGENTS.md](AGENTS.md) for routing.

| Skill | What it answers | Example request |
| --- | --- | --- |
| [wcl-data](skills/wcl-data/SKILL.md) | Completed Retail raid attempts, participant specs, bounded events, participant deaths and death windows | “What hit this player in the ten seconds before death?” |
| [wcl-rankings](skills/wcl-rankings/SKILL.md) | Retail raid encounter character rankings for same-class/same-spec reference candidates | “Find Frost Mage parses on this boss with a similar kill time.” |
| [wow-mechanics](skills/wow-mechanics/SKILL.md) | Reviewed Heroic Ula'tek mechanics, strategies and candidate Spell IDs | “Which aura and damage signals should I check for Volatile Purge?” |
| [wow-localization](skills/wow-localization/SKILL.md) | Batch zhCN names for game Spell IDs | “Show the Chinese names for these abilities, keeping the IDs.” |

## Installation

### Build the CLI

Use Go 1.25 or newer, CGO and a C compiler. The SQLite driver is built into the executable; no database service is needed. The repository does not ship a prebuilt binary. The commands below use a POSIX shell.

```sh
git clone https://github.com/Yarnus/wow-agent-skills.git
cd wow-agent-skills
CGO_ENABLED=1 go build -o build/wow .
```

With mise, the equivalent build command is `CGO_ENABLED=1 mise exec go@1.25 -- go build -o build/wow .`.

Run this offline check from the repository root. It should return JSON with `status: ok` for the bundled snapshot:

```sh
./build/wow mechanics query ulatek --branch retail --difficulty heroic --build 12.1.0.69587
```

### Register the skills

Keep the checkout in a stable location. **Copying only `SKILL.md` or a skill directory is not enough.** The skills resolve `build/wow` from the real location of their directories. They do not install or compile the CLI on demand.

Choose **one** destination per agent. Run the following from the repository root, changing `dest` as needed:

| Agent | Destination | Notes |
| --- | --- | --- |
| Pi | `~/.pi/agent/skills` | Skip linking if Pi already loads the checkout's `skills/` directory via settings. Run `/reload` after changes. |
| Codex | `~/.agents/skills` | Also discovered by Pi unless excluded in its settings. |
| Claude Code | `~/.claude/skills` | Start a new session after linking. |

```sh
root=$(pwd -P)
dest="$HOME/.agents/skills"
mkdir -p "$dest"
for name in wcl-data wcl-rankings wow-mechanics wow-localization; do
  if [ -e "$dest/$name" ] || [ -L "$dest/$name" ]; then
    echo "Already exists; check $dest/$name" >&2
    continue
  fi
  ln -s "$root/skills/$name" "$dest/$name"
done
```

For manual setup, point the agent's skill discovery path at the absolute `skills/` directory. If moving the installation, preserve `build/wow` and `skills/<name>/SKILL.md` under the same root. Verify that the agent lists all four skills.

## Configuration

Only `wcl` needs Warcraft Logs OAuth credentials. Set `WCL_CLIENT_ID` and `WCL_CLIENT_SECRET` privately in the environment of the agent process. `WCL_ID` and `WCL_SECRET` are accepted together only when neither primary variable is set. Never put credentials in prompts or command arguments.

Mechanics queries use an embedded snapshot by default. Spell lookups contact Wago Tools on a cache miss or explicit refresh. Neither needs WCL credentials.

## Usage

Run from the repository root or use the absolute path to `build/wow`. Put positional arguments before flags. Read stdout as JSON, including on exit 1: `degraded` can contain usable results, while `error` means the requested operation failed.

### Investigate a report

Replace `REPORT_CODE` with a report code or quoted official report URL. The CLI ignores URL query parameters and fragments. Use `index` when you need the actual `fight_id`, participant `actor_id` or attempt bounds. Replace the example values below with those from your report.

```sh
REPORT='REPORT_CODE'
./build/wow wcl index "$REPORT"
./build/wow wcl participants "$REPORT" --fight-id 13
./build/wow wcl deaths "$REPORT" --fight-id 13
./build/wow wcl death-window "$REPORT" --fight-id 13 --actor-id 8
./build/wow wcl analyze "$REPORT" --fight-id 13 --actors 1,5,11,6 --spells --stats
```

`death-window` defaults to 10 seconds before and 5 seconds after death. `analyze` batches **death windows**, not general fight analysis. It merges overlapping ranges and fetches up to three independent groups concurrently. Inspect every `windows[]` status. For `needs_selection`, choose a candidate and follow the [guarded selection instructions](skills/wcl-data/SKILL.md). `no_death` does not mean no damage. `--spells` resolves only positive Spell IDs in displayed events, separately from the evidence.

For damage done by one player, use `events` with role `source`; for damage taken, use `target`. Times are milliseconds from the start of the **report**, not the fight.

```sh
./build/wow wcl events "$REPORT" --fight-id 13 --start-ms 4346423 --end-ms 4361423 \
  --event-type damage --actor-id 8 --actor-role source --limit 100
```

`--limit` truncates display after pagination. Check `coverage`, `display.matched` and `display.truncated` before aggregating. The CLI does not return a full report export.

### Find reference ranking candidates

Use `participants` on the user's report first to obtain `class` and `spec`, then query `rankings` with a matching kill-duration window:

```sh
./build/wow wcl rankings \
  --encounter-id 3009 \
  --difficulty 4 \
  --class Mage \
  --spec Frost \
  --metric dps \
  --duration-min-ms 240000 \
  --duration-max-ms 360000 \
  --limit 10
```

Check `report_accessible` before passing a candidate's `report.code` and `report.fight_id` to `wcl-data`. Ranking entries are candidates, not normalized benchmarks; see [wcl-rankings](skills/wcl-rankings/SKILL.md).

### Look up names and mechanics

```sh
./build/wow spells 17 116
printf '%s\n' '[{"spell_id":17,"original_name":"Power Word: Shield"}]' | ./build/wow spells --input -
./build/wow mechanics query ulatek --branch retail --difficulty heroic
```

The last example deliberately omits the game version. It returns `degraded` / `context_unknown` and exits 1 with historical knowledge. Supply a build only when known. The six reviewed entries are not a complete encounter guide. Candidate signals are not verified detection rules. Neither a name lookup nor a mechanics snapshot establishes the report's game build.

## Caching and privacy

- WCL stores raw evidence, including player identities and unlisted report data, in `wow-agent-skills/wcl.db` under the OS user cache directory. Keep it private. `--no-cache` bypasses WCL disk storage; OAuth tokens remain process-local. A report cache hit still requires network access to check the report revision.
- Rankings are stored separately in `ranking_snapshots` with a 30-minute TTL (bypassed with `--refresh` or `--no-cache`).
- Reuse requires the same client, report and revision. Event streams must cover the requested range for the same fight and upstream Spell/type filters. Actor and time filtering happen locally. `coverage.retrieved_range_ms`, when present, describes the wider cached or merged stream.
- `--stats` writes WCL request counts, decoded bytes, cache hits and timing to stderr. Counts include OAuth but not Wago requests.
- Spell snapshots use separate SQLite files per requested build in `~/.cache/wow-localization`. Use `./build/wow spells 17 --refresh` to refresh the default snapshot. A build mismatch never replaces a requested build's cache. `--cache-dir DIR` selects a different location for the command, including both stores in an annotated batch.

### Maintain the WCL cache

Writing a report index removes older revisions for that client and report. Writing a ranking page removes expired pages. Manual maintenance covers **all clients and reports** in the selected `wcl.db`, needs no credentials and leaves spell databases alone.

```sh
./build/wow cache prune --dry-run
./build/wow cache prune
./build/wow cache clear --dry-run
./build/wow cache clear --yes
```

Add `--cache-dir DIR` to target another WCL cache. `report_rows` and `ranking_rows` count rows selected for deletion (preview) or deleted. Prune keeps the newest indexed revision per client/report and rankings up to 30 minutes old. Clear removes all WCL rows. SQLite can reuse freed space without shrinking the database file.

## Updates

From the same checkout, pull and rebuild. The mechanics snapshot is embedded at build time. Existing symlinks do not need to be recreated.

```sh
git pull --ff-only
CGO_ENABLED=1 go build -o build/wow .
```

Reload the agent's skills or start a fresh session. If the checkout moved, update the links or configured discovery path.

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
go test -run '^$' -bench BenchmarkLargeEvents -benchmem
```

Tests use synthetic HTTP responses and de-identified [mechanics](tests/fixtures/mechanics/) and [WCL](tests/fixtures/wcl/) fixtures. They require no live credentials.
