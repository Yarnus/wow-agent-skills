package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type event struct {
	Timestamp                         float64
	Type                              string
	SourceID, TargetID, AbilityGameID *int
	Feign                             *bool
	raw                               json.RawMessage
}

func (e event) MarshalJSON() ([]byte, error) { return e.raw, nil }
func (e *event) UnmarshalJSON(data []byte) error {
	type fields event
	bad := failure("malformed_upstream_data", "Malformed WCL event")
	var value struct {
		fields
		Timestamp *float64
		Type      *string
	}
	if json.Unmarshal(data, &value) != nil || value.Timestamp == nil || value.Type == nil {
		return bad
	}
	*e = event(value.fields)
	e.Timestamp = *value.Timestamp
	e.Type = *value.Type
	if e.AbilityGameID != nil && *e.AbilityGameID < 0 || e.Type == "death" && e.TargetID == nil {
		return bad
	}
	// Explicit null is invalid for optional IDs and death flags, unlike omission.
	if bytes.Contains(data, []byte("null")) {
		var obj map[string]json.RawMessage
		if json.Unmarshal(data, &obj) != nil {
			return bad
		}
		for _, k := range []string{"sourceID", "targetID", "abilityGameID", "feign"} {
			if string(obj[k]) == "null" && (k != "feign" || e.Type == "death") {
				return bad
			}
		}
	}
	e.raw = bytes.Clone(data)
	return nil
}
func (e event) matches(id int, role string) bool {
	return id == 0 || role != "target" && e.SourceID != nil && *e.SourceID == id || role != "source" && e.TargetID != nil && *e.TargetID == id
}
func (e event) feigning() bool { return e.Feign != nil && *e.Feign }

type stream struct {
	Events     []event
	Pages      int
	Start, End float64
}

func (s stream) pagination() object { return object{"pages": s.Pages, "terminated_explicitly": true} }
func (s stream) selectEvents(lo, hi float64, actor int, role string) []event {
	result := []event{}
	for _, e := range s.Events {
		if e.Timestamp >= lo && e.Timestamp <= hi && e.matches(actor, role) {
			result = append(result, e)
		}
	}
	return result
}
func (s stream) disclose(cov object, lo, hi float64) {
	if s.Start != lo || s.End != hi {
		cov["retrieved_range_ms"] = []float64{s.Start, s.End}
	}
}
func expression(kind string, spell int) string {
	filters := []string{}
	if kind != "" {
		filters = append(filters, "type = '"+kind+"'")
	}
	if spell > 0 {
		filters = append(filters, "ability.id = "+strconv.Itoa(spell))
	}
	return strings.Join(filters, " AND ")
}
func (c *client) pages(fight int, start, end float64, kind string, spell int) (stream, error) {
	expr := expression(kind, spell)
	key := fmt.Sprintf("events:v2:%d:%s", fight, expr)
	if data, lo, hi := c.load(key, start, end); data != nil {
		var cached stream
		if json.Unmarshal(data, &cached) == nil && cached.Start == lo && cached.End == hi && cached.Pages > 0 && cached.Events != nil {
			return cached, nil
		}
	}
	result := stream{Start: start, End: end, Events: []event{}}
	cursor := start
	for {
		raw, _, err := c.report(eventQuery, object{"fightIDs": []int{fight}, "startTime": cursor, "endTime": end, "filterExpression": expr})
		if err != nil {
			return stream{}, err
		}
		var page struct {
			Events struct {
				Data              []event
				NextPageTimestamp json.RawMessage
			}
		}
		if json.Unmarshal(raw, &page) != nil || page.Events.Data == nil || page.Events.NextPageTimestamp == nil {
			return stream{}, failure("malformed_upstream_data", "Malformed event page or missing pagination cursor")
		}
		for _, e := range page.Events.Data {
			if e.Timestamp < cursor || e.Timestamp > end || len(result.Events) > 0 && e.Timestamp < result.Events[len(result.Events)-1].Timestamp || kind != "" && e.Type != kind || spell != 0 && (e.AbilityGameID == nil || *e.AbilityGameID != spell) {
				return stream{}, failure("malformed_upstream_data", "Event range, order or filter mismatch")
			}
			result.Events = append(result.Events, e)
		}
		result.Pages++
		if string(page.Events.NextPageTimestamp) == "null" {
			break
		}
		var next float64
		if json.Unmarshal(page.Events.NextPageTimestamp, &next) != nil || next <= cursor || next > end {
			return stream{}, failure("malformed_upstream_data", "Invalid pagination cursor")
		}
		if n := len(page.Events.Data); n > 0 && next < page.Events.Data[n-1].Timestamp {
			return stream{}, failure("malformed_upstream_data", "Pagination cursor precedes the last event")
		}
		cursor = next
	}
	if c.db != nil {
		if b, err := json.Marshal(result); err == nil {
			c.store(key, start, end, b)
		}
	}
	return result, nil
}
func publish(result object, events []event, actor, limit int, allActors bool) {
	ids := map[int]bool{}
	if actor != 0 {
		ids[actor] = true
	}
	result["events"], result["display"] = events[:min(limit, len(events))], display(len(events), limit)
	if !allActors {
		events = events[:min(limit, len(events))]
	}
	for _, e := range events {
		if e.SourceID != nil {
			ids[*e.SourceID] = true
		}
		if e.TargetID != nil {
			ids[*e.TargetID] = true
		}
	}
	actorsFor(result, ids, true)
}
func optional[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}
func (c *client) events(result object, f *attempt, o options) error {
	lo, hi := max(f.Start, o.start), min(f.End, o.end)
	if lo > hi {
		return failure("invalid_selection", "Range outside attempt")
	}
	start, end := math.Floor(lo), math.Ceil(hi)
	s, err := c.pages(f.ID, start, end, o.kind, o.spell)
	if err != nil {
		return err
	}
	if o.actor != 0 && o.role == "" {
		o.role = "either"
	}
	publish(result, s.selectEvents(lo, hi, o.actor, o.role), o.actor, o.limit, false)
	result["query"] = object{"requested_range_ms": []float64{o.start, o.end}, "actual_range_ms": []float64{lo, hi}, "filters": object{"actor_id": optional(o.actor), "actor_role": optional(o.role), "event_type": optional(o.kind), "spell_id": optional(o.spell)}}
	cov := coverage("bounded_attempt_events")
	result["coverage"] = cov
	cov["upstream_range_ms"], cov["upstream_filter"], cov["local_filter"] = []float64{start, end}, optional(expression(o.kind, o.spell)), "report-relative timestamp"
	cov["event_pagination"] = s.pagination()
	s.disclose(cov, start, end)
	cov["whole_attempt_events"] = lo == f.Start && hi == f.End && o.actor == 0 && o.spell == 0 && o.kind == ""
	if o.actor != 0 {
		cov["actor_filter"] = "local " + o.role + "ID"
		if o.role == "either" {
			cov["actor_filter"] = "local sourceID or targetID"
		}
	}
	return nil
}
