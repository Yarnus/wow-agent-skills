package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const rankingTTL = 30 * time.Minute

var accessibleReportCode = regexp.MustCompile(`^[A-Za-z0-9]+$`)

const rankingsQuery = `
query EncounterRankings(
  $encounterID: Int!,
  $difficulty: Int!,
  $className: String!,
  $specName: String!,
  $metric: CharacterRankingMetricType!,
  $partition: Int,
  $page: Int!,
  $includeCombatantInfo: Boolean!
) {
  worldData {
    encounter(id: $encounterID) {
      id
      name
      characterRankings(
        difficulty: $difficulty
        className: $className
        specName: $specName
        metric: $metric
        partition: $partition
        page: $page
        includeCombatantInfo: $includeCombatantInfo
      )
    }
  }
}
`

func parseRankings(args []string) (options, error) {
	o := options{command: "rankings"}
	invalid := failure("invalid_input", "Invalid rankings parameters")
	fs := o.wclFlags()
	fs.BoolVar(&o.refresh, "refresh", false, "bypass cached rankings and fetch fresh data")
	decimalFlag(fs, &o.encounter, "encounter-id", 0, "WCL encounter ID")
	decimalFlag(fs, &o.difficulty, "difficulty", 0, "WCL difficulty ID")
	fs.StringVar(&o.class, "class", "", "class name (e.g. Mage)")
	fs.StringVar(&o.spec, "spec", "", "specialization name (e.g. Frost)")
	fs.StringVar(&o.metric, "metric", "dps", "dps, hps or bossdps")
	decimalFlag(fs, &o.partition, "partition", 0, "optional WCL partition ID")
	decimalFlag(fs, &o.page, "page", 1, "ranking page (1-based)")
	fs.BoolVar(&o.combatantInfo, "include-combatant-info", false, "include talents and gear summary")
	fs.Float64Var(&o.durationMin, "duration-min-ms", -1, "minimum kill duration in ms")
	fs.Float64Var(&o.durationMax, "duration-max-ms", -1, "maximum kill duration in ms")
	decimalFlag(fs, &o.limit, "limit", 10, "display limit")
	set := parseWCLFlags(fs, args)
	if set == nil {
		return o, invalid
	}
	if o.encounter <= 0 || o.difficulty <= 0 || o.class == "" || o.spec == "" {
		return o, invalid
	}
	if !slices.Contains([]string{"dps", "hps", "bossdps"}, o.metric) {
		return o, invalid
	}
	if set["partition"] && o.partition <= 0 || o.page <= 0 || o.limit < 0 {
		return o, invalid
	}
	if set["duration-min-ms"] && !validTime(o.durationMin) {
		return o, invalid
	}
	if set["duration-max-ms"] && !validTime(o.durationMax) {
		return o, invalid
	}
	if set["duration-min-ms"] && set["duration-max-ms"] && o.durationMin > o.durationMax {
		return o, invalid
	}
	return o, nil
}

func (c *client) rankingCacheKey(o options) string {
	var partition any
	if o.partition > 0 {
		partition = o.partition
	}
	raw, _ := json.Marshal(object{
		"client":                 c.clientKey,
		"encounter_id":           o.encounter,
		"difficulty":             o.difficulty,
		"class":                  o.class,
		"spec":                   o.spec,
		"metric":                 o.metric,
		"partition":              partition,
		"page":                   o.page,
		"include_combatant_info": o.combatantInfo,
	})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (c *client) loadRanking(key string, now time.Time) ([]byte, int64, bool) {
	if c.db == nil {
		return nil, 0, false
	}
	var data, digest []byte
	var fetchedAt int64
	err := c.db.QueryRow(`SELECT payload,digest,fetched_at_unix_ms FROM ranking_snapshots WHERE query_hash=?`, key).Scan(&data, &digest, &fetchedAt)
	if err != nil {
		return nil, 0, false
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], digest) {
		return nil, 0, false
	}
	age := now.UnixMilli() - fetchedAt
	if age < 0 || age > rankingTTL.Milliseconds() {
		return nil, 0, false
	}
	c.hits.Add(1)
	return data, fetchedAt, true
}

func (c *client) storeRanking(key string, fetchedAt int64, data []byte) {
	if c.db == nil {
		return
	}
	sum := sha256.Sum256(data)
	now := time.Now()
	if _, err := c.db.Exec(`INSERT INTO ranking_snapshots VALUES(?,?,?,?)
 ON CONFLICT(query_hash) DO UPDATE SET fetched_at_unix_ms=excluded.fetched_at_unix_ms,
 payload=excluded.payload, digest=excluded.digest
 WHERE excluded.fetched_at_unix_ms >= ranking_snapshots.fetched_at_unix_ms
 OR ranking_snapshots.fetched_at_unix_ms > ?`, key, fetchedAt, data, sum[:], now.UnixMilli()); err != nil {
		fmt.Fprintln(os.Stderr, "WCL ranking cache write failed")
		return
	}
	if _, err := c.db.Exec("DELETE FROM ranking_snapshots WHERE "+expiredRanking, now.Add(-rankingTTL).UnixMilli()); err != nil {
		fmt.Fprintln(os.Stderr, "WCL ranking cache prune failed")
	}
}

type rawEncounterRanking struct {
	ID                int
	Name              string
	CharacterRankings json.RawMessage
}

type rawRankingPage struct {
	Page         int
	HasMorePages *bool
	Rankings     []rawRankingEntry
}

type rawRankingEntry struct {
	Name        string
	Class       string
	Spec        string
	Amount      *float64
	Duration    *float64
	StartTime   *float64
	BracketData any
	Server      *struct {
		Name   string
		Region string
	}
	Guild *struct {
		Name string
	}
	Report *struct {
		Code      string
		FightID   int
		StartTime *float64
	}
	Talents any
	Gear    any
}

func (c *client) rankings(o options) (object, error) {
	now := time.Now()
	key := c.rankingCacheKey(o)
	var raw json.RawMessage
	var fetchedAt int64
	cacheHit := false
	if !o.noCache && !o.refresh {
		if cached, ts, ok := c.loadRanking(key, now); ok {
			raw = cached
			fetchedAt = ts
			cacheHit = true
		}
	}
	if !cacheHit {
		vars := object{
			"encounterID":          o.encounter,
			"difficulty":           o.difficulty,
			"className":            o.class,
			"specName":             o.spec,
			"metric":               o.metric,
			"page":                 o.page,
			"includeCombatantInfo": o.combatantInfo,
		}
		if o.partition > 0 {
			vars["partition"] = o.partition
		}
		var envelope struct {
			WorldData struct {
				Encounter *rawEncounterRanking
			}
		}
		if err := c.graphql(rankingsQuery, vars, &envelope); err != nil {
			return nil, err
		}
		if envelope.WorldData.Encounter == nil {
			return nil, failure("invalid_selection", "Encounter not found or inaccessible")
		}
		encoded, err := json.Marshal(envelope.WorldData.Encounter)
		if err != nil {
			return nil, failure("malformed_upstream_data", "Invalid ranking payload")
		}
		raw = encoded
		fetchedAt = now.UnixMilli()
	}
	res, err := buildRankingsResult(raw, o, cacheHit, fetchedAt)
	if err != nil {
		return nil, err
	}
	if !cacheHit && !o.noCache {
		c.storeRanking(key, fetchedAt, raw)
	}
	return res, nil
}

func sameRankingName(actual, requested string) bool {
	a := strings.Join(strings.Fields(actual), "")
	b := strings.Join(strings.Fields(requested), "")
	return a != "" && strings.EqualFold(a, b)
}

func buildRankingsResult(raw json.RawMessage, o options, cacheHit bool, fetchedAt int64) (object, error) {
	bad := failure("malformed_upstream_data", "Malformed WCL characterRankings response")
	var enc rawEncounterRanking
	if json.Unmarshal(raw, &enc) != nil || enc.ID != o.encounter || len(enc.CharacterRankings) == 0 || string(enc.CharacterRankings) == "null" {
		return nil, bad
	}
	// Some responses omit the page; reject an explicit conflicting value.
	rp := rawRankingPage{Page: o.page}
	if json.Unmarshal(enc.CharacterRankings, &rp) != nil || rp.Rankings == nil || rp.HasMorePages == nil || rp.Page != o.page {
		return nil, bad
	}
	candidates := []object{}
	inaccessible := 0
	for i, r := range rp.Rankings {
		if !sameRankingName(r.Class, o.class) || !sameRankingName(r.Spec, o.spec) {
			return nil, bad
		}
		if r.Amount == nil || r.Duration == nil || !finite(*r.Amount) || !finite(*r.Duration) || *r.Duration < 0 {
			return nil, bad
		}
		if o.durationMin >= 0 && *r.Duration < o.durationMin {
			continue
		}
		if o.durationMax >= 0 && *r.Duration > o.durationMax {
			continue
		}
		var server, region, guild *string
		if r.Server != nil {
			if r.Server.Name != "" {
				s := r.Server.Name
				server = &s
			}
			if r.Server.Region != "" {
				reg := r.Server.Region
				region = &reg
			}
		}
		if r.Guild != nil && r.Guild.Name != "" {
			g := r.Guild.Name
			guild = &g
		}
		accessible := false
		var report any
		if r.Report != nil && accessibleReportCode.MatchString(r.Report.Code) && r.Report.FightID > 0 {
			accessible = true
			report = object{
				"code":               r.Report.Code,
				"fight_id":           r.Report.FightID,
				"start_time_unix_ms": r.Report.StartTime,
			}
		} else {
			inaccessible++
		}
		item := object{
			"rank_index":         i + 1,
			"name":               r.Name,
			"class":              r.Class,
			"spec":               r.Spec,
			"server":             server,
			"region":             region,
			"amount":             *r.Amount,
			"duration_ms":        *r.Duration,
			"start_time_unix_ms": r.StartTime,
			"bracket_data":       r.BracketData,
			"guild":              guild,
			"report":             report,
			"report_accessible":  accessible,
		}
		if o.combatantInfo {
			item["combatant_info"] = object{"talents": r.Talents, "gear": r.Gear}
		}
		candidates = append(candidates, item)
	}
	matched := len(candidates)
	returned := min(matched, o.limit)
	candidates = candidates[:returned]
	warnings := []string{
		"Ranking candidates are not automatically normalized for external buffs, kill-time differences, or encounter strategy.",
	}
	if inaccessible > 0 {
		warnings = append(warnings, fmt.Sprintf("%d matching candidate(s) have missing or inaccessible report anchors.", inaccessible))
	}
	var partition, durMin, durMax any
	if o.partition > 0 {
		partition = o.partition
	}
	if o.durationMin >= 0 {
		durMin = o.durationMin
	}
	if o.durationMax >= 0 {
		durMax = o.durationMax
	}
	return object{
		"status": "ok",
		"error":  nil,
		"source": object{
			"provider":   "Warcraft Logs",
			"endpoint":   apiURL,
			"url":        fmt.Sprintf("https://www.warcraftlogs.com/zone/rankings/encounter/%d", enc.ID),
			"time_basis": "unix_ms_and_duration_ms",
		},
		"applicability": object{
			"branch":         "retail",
			"encounter_id":   enc.ID,
			"encounter_name": enc.Name,
			"difficulty_id":  o.difficulty,
			"class":          o.class,
			"spec":           o.spec,
			"partition":      partition,
			"metric":         o.metric,
		},
		"query": object{
			"encounter_id":           o.encounter,
			"difficulty_id":          o.difficulty,
			"class":                  o.class,
			"spec":                   o.spec,
			"metric":                 o.metric,
			"partition":              partition,
			"page":                   o.page,
			"include_combatant_info": o.combatantInfo,
			"duration_min_ms":        durMin,
			"duration_max_ms":        durMax,
			"limit":                  o.limit,
		},
		"coverage": object{
			"scope":                       "encounter_character_rankings",
			"query_complete":              true,
			"qualified_reference_samples": false,
		},
		"pagination": object{
			"page":           rp.Page,
			"has_more_pages": *rp.HasMorePages,
		},
		"display": display(matched, o.limit),
		"cache": object{
			"hit":                cacheHit,
			"fetched_at_unix_ms": fetchedAt,
			"ttl_seconds":        int(rankingTTL.Seconds()),
		},
		"candidates": candidates,
		"warnings":   warnings,
	}, nil
}
