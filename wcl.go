package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type options struct {
	command, code, dir, role, kind                               string
	class, spec, metric                                          string
	fight, actor, ordinal, spell, limit, before, after, revision int
	encounter, difficulty, partition, page                       int
	start, end, timestamp, durationMin, durationMax              float64
	ids                                                          []int
	stats, noCache, localize, refresh, combatantInfo             bool
}

// flag.IntVar interprets leading zeros as octal.
type decimalInt int

func (v *decimalInt) String() string { return strconv.Itoa(int(*v)) }
func (v *decimalInt) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err == nil {
		*v = decimalInt(n)
	}
	return err
}

func decimalFlag(fs *flag.FlagSet, dest *int, name string, initial int, usage string) {
	*dest = initial
	fs.Var((*decimalInt)(dest), name, usage)
}

func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
func parseWCL(args []string) (options, error) {
	o := options{revision: -1}
	invalid := failure("invalid_input", "Invalid WCL command, report, IDs, range or guards")
	if len(args) < 1 {
		return o, invalid
	}
	o.command = args[0]
	if o.command == "rankings" {
		return parseRankings(args[1:])
	}
	if len(args) < 2 {
		return o, invalid
	}
	o.code = args[1]
	if strings.Contains(o.code, "://") {
		match := regexp.MustCompile(`^(?i:https://(?:(?:www|cn)\.)?warcraftlogs\.com)/reports/([A-Za-z0-9]+)/?(?:[?#].*)?$`).FindStringSubmatch(o.code)
		if match == nil {
			return o, invalid
		}
		o.code = match[1]
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9]+$`).MatchString(o.code) {
		return o, invalid
	}
	fs := o.wclFlags()
	if o.command != "index" {
		decimalFlag(fs, &o.fight, "fight-id", 0, "attempt ID")
		decimalFlag(fs, &o.limit, "limit", 100, "display limit")
	}
	var actors string
	switch o.command {
	case "index", "deaths":
	case "participants":
		decimalFlag(fs, &o.revision, "expected-revision", -1, "report revision")
	case "events":
		fs.Float64Var(&o.start, "start-ms", -1, "range start")
		fs.Float64Var(&o.end, "end-ms", -1, "range end")
		decimalFlag(fs, &o.actor, "actor-id", 0, "participant")
		fs.StringVar(&o.role, "actor-role", "", "source, target or either")
		fs.StringVar(&o.kind, "event-type", "", "damage, cast, applydebuff or removedebuff")
		decimalFlag(fs, &o.spell, "spell-id", 0, "spell ID")
		decimalFlag(fs, &o.revision, "expected-revision", -1, "report revision")
	case "analyze", "death-window":
		if o.command == "analyze" {
			fs.StringVar(&actors, "actors", "", "comma-separated participants")
			fs.BoolVar(&o.localize, "spells", false, "resolve displayed spell IDs in zhCN")
		} else {
			decimalFlag(fs, &o.actor, "actor-id", 0, "participant")
			decimalFlag(fs, &o.ordinal, "death", 0, "death ordinal")
			decimalFlag(fs, &o.revision, "expected-revision", -1, "report revision")
			fs.Float64Var(&o.timestamp, "expected-death-timestamp", -1, "death timestamp")
		}
		decimalFlag(fs, &o.before, "before-ms", 10000, "time before death")
		decimalFlag(fs, &o.after, "after-ms", 5000, "time after death")
	default:
		return o, invalid
	}
	set := parseWCLFlags(fs, args[2:])
	if set == nil || o.command != "index" && o.fight <= 0 || min(o.limit, o.before, o.after) < 0 {
		return o, invalid
	}
	if set["expected-revision"] && o.revision < 0 {
		return o, invalid
	}
	switch o.command {
	case "events":
		if !o.validEvents(set) {
			return o, invalid
		}
	case "death-window":
		if !o.validDeath(set) {
			return o, invalid
		}
		o.ids = []int{o.actor}
	case "analyze":
		o.ids = parseActors(actors)
		if len(o.ids) == 0 {
			return o, invalid
		}
	}
	return o, nil
}

func (o *options) wclFlags() *flag.FlagSet {
	fs := flag.NewFlagSet(o.command, flag.ContinueOnError)
	fs.StringVar(&o.dir, "cache-dir", "", "SQLite cache directory")
	fs.BoolVar(&o.noCache, "no-cache", false, "disable disk cache")
	fs.BoolVar(&o.stats, "stats", false, "write timings and request counts to stderr")
	return fs
}

func parseWCLFlags(fs *flag.FlagSet, args []string) map[string]bool {
	if fs.Parse(args) != nil || fs.NArg() != 0 || emptyFlag(fs) {
		return nil
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}

func validTime(ms float64) bool { return finite(ms) && ms >= 0 }

func (o options) validEvents(set map[string]bool) bool {
	if !validTime(o.start) || !validTime(o.end) || o.start >= o.end {
		return false
	}
	if set["actor-id"] && o.actor <= 0 || set["spell-id"] && o.spell <= 0 {
		return false
	}
	if set["actor-role"] && (o.actor == 0 || !slices.Contains([]string{"source", "target", "either"}, o.role)) {
		return false
	}
	return !set["event-type"] || slices.Contains([]string{"damage", "cast", "applydebuff", "removedebuff"}, o.kind)
}

func (o options) validDeath(set map[string]bool) bool {
	if o.actor <= 0 || set["death"] && o.ordinal <= 0 {
		return false
	}
	if set["expected-revision"] != set["expected-death-timestamp"] {
		return false
	}
	return !set["expected-revision"] || o.ordinal > 0 && validTime(o.timestamp)
}

func parseActors(actors string) []int {
	var ids []int
	seen := map[int]bool{}
	for _, v := range strings.Split(actors, ",") {
		id, err := strconv.Atoi(v)
		if err != nil || id <= 0 || seen[id] {
			return nil
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

func wcl(args []string) (object, error) {
	o, err := parseWCL(args)
	if err != nil {
		return nil, err
	}
	c := newClient(o.code)
	start := time.Now()
	if o.stats {
		defer func() {
			fmt.Fprintf(os.Stderr, "requests=%d decoded_bytes=%d cache_hits=%d elapsed_ms=%d\n", c.calls.Load(), c.bytes.Load(), c.hits.Load(), time.Since(start).Milliseconds())
		}()
	}
	if err = c.login(); err != nil {
		return nil, err
	}
	if !o.noCache {
		if err = c.initCache(o.dir); err != nil {
			if c.db != nil {
				c.db.Close()
				c.db = nil
			}
			fmt.Fprintln(os.Stderr, "WCL cache unavailable; using network")
		} else {
			defer c.db.Close()
		}
	}
	var result object
	if o.command == "rankings" {
		result, err = c.rankings(o)
	} else {
		result, err = c.execute(o)
	}
	if err == nil && o.localize {
		annotate(result, o.dir)
	}
	return result, err
}

// Only annotate displayed evidence. Never infer a game build from a report.
func annotate(result object, dir string) {
	seen := map[int]bool{}
	args := []string{}
	for _, w := range result["windows"].([]object) {
		events, _ := w["events"].([]event)
		for _, e := range events {
			if id := e.AbilityGameID; id != nil && *id > 0 && !seen[*id] {
				seen[*id] = true
				args = append(args, strconv.Itoa(*id))
			}
		}
	}
	if len(args) == 0 {
		return
	}
	if dir != "" {
		args = append(args, "--cache-dir", dir)
	}
	names, _ := spells(args)
	result["localization"] = names
	if names["status"] != "ok" {
		result["status"] = "degraded"
		result["error"] = names["error"]
	}
}
func (c *client) execute(o options) (object, error) {
	idx, err := c.indexData(o.command == "index")
	if err != nil {
		return nil, err
	}
	if o.revision >= 0 && o.revision != c.revision {
		return nil, failure("revision_changed", "Unexpected Report Revision")
	}
	if o.command == "index" {
		return idx.result(c, nil), nil
	}
	i := slices.IndexFunc(idx.attempts, func(f attempt) bool { return f.ID == o.fight })
	if i < 0 {
		return nil, failure("invalid_selection", "Unsupported Boss Attempt")
	}
	f := &idx.attempts[i]
	for _, id := range append(o.ids, o.actor) {
		if id != 0 && f.player(id) == nil {
			return nil, failure("invalid_selection", "Actor is not a participant")
		}
	}
	result := idx.result(c, f)
	if o.command == "events" {
		err = c.events(result, f, o)
	} else if o.command == "participants" {
		err = c.participants(result, f, o)
	} else {
		s, e := c.pages(f.ID, f.Start, f.End, "death", 0)
		if e != nil {
			return nil, e
		}
		if o.command == "deaths" {
			deathResult(result, f, s, 0, o.limit)
		} else {
			result, err = c.windows(idx, f, s, o)
		}
	}
	if err != nil {
		return nil, err
	}
	if err = c.check(); err != nil {
		return nil, err
	}
	return result, nil
}
