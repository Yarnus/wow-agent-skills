package main

import (
	"cmp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
)

func classify(s stream, f *attempt, actor int) ([]event, []object, object) {
	candidates, records := []event{}, []object{}
	excluded, missing := 0, 0
	ordinals := map[int]int{}
	for _, e := range s.Events {
		id := *e.TargetID
		if e.Timestamp < f.Start || e.Timestamp > f.End || actor != 0 && actor != id || f.player(id) == nil {
			continue
		}
		if e.feigning() {
			excluded++
			continue
		}
		if e.Feign == nil {
			missing++
		}
		ordinals[id]++
		candidates = append(candidates, e)
		record := object{"death": ordinals[id], "timestamp": e.Timestamp}
		if actor == 0 {
			record["actor_id"] = id
		}
		records = append(records, record)
	}
	return candidates, records, object{"candidate_count": len(records), "excluded_feign_count": excluded, "missing_feign_count": missing, "policy": "exclude_explicit_true"}
}
func deathResult(result object, f *attempt, s stream, actor, limit int) []event {
	deaths, records, classification := classify(s, f, actor)
	cov := coverage("participant_deaths")
	cov["death_search_scope"] = "all_actor_deaths"
	cov["death_search_window_ms"] = []float64{f.Start, f.End}
	cov["death_pagination"] = s.pagination()
	result["death_classification"], result["coverage"] = classification, cov
	if len(records) == 0 {
		result["status"] = "no_death"
	}
	if actor == 0 {
		ids := map[int]bool{}
		for _, p := range f.Players {
			ids[p.ID] = true
		}
		actorsFor(result, ids, false)
		cov["actor_filter"] = "local targetID against attempt participants"
	} else {
		result["identity"].(object)["actor_id"] = actor
		result["participant"] = f.player(actor)
		source := result["source"].(object)
		source["url"] = source["url"].(string) + "&source=" + strconv.Itoa(actor)
		cov["actor_filter"], cov["query_complete"] = "local targetID", false
		limit = len(records)
	}
	result["deaths"], result["display"] = records[:min(limit, len(records))], display(len(records), limit)
	return deaths
}

type window struct {
	actor     int
	death     event
	requested [2]float64
	lo, hi    float64
	result    object
}

func planWindow(result object, f *attempt, s stream, o options) (*window, error) {
	candidates := deathResult(result, f, s, o.actor, o.limit)
	if o.ordinal == 0 && len(candidates) != 1 {
		actorsFor(result, map[int]bool{o.actor: true}, false)
		if len(candidates) > 1 {
			result["status"] = "needs_selection"
		}
		return nil, nil
	}
	ordinal := max(o.ordinal, 1)
	if ordinal > len(candidates) {
		return nil, failure("invalid_selection", "Death ordinal does not identify a candidate")
	}
	selected := candidates[ordinal-1]
	if o.revision >= 0 && selected.Timestamp != o.timestamp {
		return nil, failure("invalid_selection", "Selected death timestamp does not match")
	}
	requested := [2]float64{selected.Timestamp - float64(o.before), selected.Timestamp + float64(o.after)}
	return &window{o.actor, selected, requested, max(f.Start, requested[0]), min(f.End, requested[1]), result}, nil
}
func (w *window) finish(s stream, limit int) error {
	events := s.selectEvents(w.lo, w.hi, w.actor, "either")
	if !slices.ContainsFunc(events, func(e event) bool {
		return e.Type == "death" && e.Timestamp == w.death.Timestamp && *e.TargetID == w.actor && !e.feigning()
	}) {
		return failure("inconsistent_window", "Selected death is missing from the retrieved event window")
	}
	cov := w.result["coverage"].(object)
	cov["scope"], cov["query_complete"] = "participant_source_or_target", true
	cov["requested_window_ms"], cov["actual_window_ms"] = w.requested, []float64{w.lo, w.hi}
	cov["upstream_window_scope"], cov["actor_filter"], cov["event_pagination"] = "all_actors", "local sourceID or targetID", s.pagination()
	s.disclose(cov, w.lo, w.hi)
	w.result["death"] = w.death
	publish(w.result, events, w.actor, limit, true)
	return nil
}

type group struct {
	lo, hi  float64
	windows []*window
}

func merge(windows []*window) []group {
	slices.SortFunc(windows, func(a, b *window) int { return cmp.Compare(a.lo, b.lo) })
	var groups []group
	for _, w := range windows {
		if len(groups) == 0 || w.lo > groups[len(groups)-1].hi {
			groups = append(groups, group{lo: w.lo})
		}
		g := &groups[len(groups)-1]
		g.hi = max(g.hi, w.hi)
		g.windows = append(g.windows, w)
	}
	return groups
}
func (c *client) windows(idx *reportIndex, f *attempt, s stream, o options) (object, error) {
	if o.revision >= 0 {
		if err := c.check(); err != nil {
			return nil, err
		}
	}
	results := []object{}
	var windows []*window
	for _, id := range o.ids {
		result := idx.result(c, f)
		results = append(results, result)
		o.actor = id
		w, err := planWindow(result, f, s, o)
		if err != nil {
			return nil, err
		}
		if w != nil {
			windows = append(windows, w)
		}
	}
	groups := merge(windows)
	var wg sync.WaitGroup
	var rateLimited atomic.Bool
	sem := make(chan struct{}, 3)
	errs := make([]error, len(groups))
	for i, g := range groups {
		sem <- struct{}{}
		if rateLimited.Load() {
			<-sem
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			data, err := c.pages(f.ID, g.lo, g.hi, "", 0)
			if err != nil {
				if e, ok := err.(*commandError); ok && e.code == "rate_limited" {
					rateLimited.Store(true)
				}
				errs[i] = err
				return
			}
			for _, w := range g.windows {
				if err = w.finish(data, o.limit); err != nil {
					errs[i] = err
					return
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	if o.command == "death-window" {
		return results[0], nil
	}
	return object{"status": "ok", "error": nil, "identity": object{"report_code": c.code, "report_revision": c.revision, "fight_id": f.ID}, "windows": results, "window_groups": len(groups)}, nil
}
