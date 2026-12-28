package main

import (
	"sync/atomic"
	"testing"
)

const samplePlayerDetails = `"playerDetails":{"data":{"playerDetails":{` +
	`"tanks":[{"id":10,"name":"T1","specs":[{"spec":"Protection"}],"minItemLevel":630,"maxItemLevel":634}],` +
	`"healers":[{"id":11,"name":"H1","specs":[{"spec":"Holy"},{"spec":"Discipline"}],"minItemLevel":628}],` +
	`"dps":[{"id":12,"name":"D1","specs":[],"maxItemLevel":635}]` +
	`}}}`

func TestParticipantsLookupWarningsAndCache(t *testing.T) {
	var revision atomic.Int32
	revision.Store(2)
	var detailCalls atomic.Int32
	c := synthetic(t, func(_ int, q string, v object) (int, string) {
		rev := int(revision.Load())
		switch q {
		case reportQuery:
			return rev, testReport
		case playerDetailsQuery:
			detailCalls.Add(1)
			return rev, samplePlayerDetails
		}
		return rev, ""
	})
	if err := c.initCache(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer c.db.Close()

	o := optionsFor(t, "participants ABC --fight-id 7 --expected-revision 2")
	r, err := c.execute(o)
	if err != nil {
		t.Fatal(err)
	}
	if detailCalls.Load() != 1 {
		t.Fatalf("expected 1 playerDetails call, got %d", detailCalls.Load())
	}
	parts := r["participants"].([]object)
	if len(parts) != 4 {
		t.Fatalf("expected 4 participants, got %d", len(parts))
	}
	// Actor 10: tank, Protection, ilvl 632
	if parts[0]["role"] != "tank" || parts[0]["spec"] != "Protection" || *parts[0]["item_level"].(*float64) != 632 {
		t.Fatalf("unexpected actor 10: %v", parts[0])
	}
	// Actor 11: healer, multi-spec (Holy primary)
	if parts[1]["role"] != "healer" || parts[1]["spec"] != "Holy" || len(parts[1]["specs"].([]string)) != 2 {
		t.Fatalf("unexpected actor 11: %v", parts[1])
	}
	// Actor 12: dps, no spec
	if parts[2]["role"] != "dps" || parts[2]["spec"] != nil {
		t.Fatalf("unexpected actor 12: %v", parts[2])
	}
	// Actor 13: missing from playerDetails
	if parts[3]["role"] != nil || parts[3]["spec"] != nil {
		t.Fatalf("unexpected actor 13: %v", parts[3])
	}
	if len(r["warnings"].([]string)) != 3 {
		t.Fatalf("expected 3 warnings (missing, no-spec, multi-spec), got %v", r["warnings"])
	}
	if r["coverage"].(object)["scope"] != "attempt_participant_details" {
		t.Fatalf("unexpected coverage: %v", r["coverage"])
	}

	// Second call hits cache without extra playerDetails request.
	if _, err := c.execute(o); err != nil || detailCalls.Load() != 1 {
		t.Fatalf("expected cache hit: calls=%d err=%v", detailCalls.Load(), err)
	}

	// Truncation preserves matched count.
	trunc := optionsFor(t, "participants ABC --fight-id 7 --limit 2")
	rTrunc, err := c.execute(trunc)
	if err != nil {
		t.Fatal(err)
	}
	disp := rTrunc["display"].(object)
	if disp["matched"] != 4 || disp["returned"] != 2 || disp["truncated"] != true || len(rTrunc["participants"].([]object)) != 2 {
		t.Fatalf("unexpected display truncation: %v", disp)
	}

	// Revision bump rejects stale guard and invalidates cache for fresh call.
	revision.Store(3)
	if rBad, err := c.execute(o); err == nil || rBad != nil || errorResult(err)["error"] != "revision_changed" {
		t.Fatalf("expected revision_changed, got r=%v err=%v", rBad, err)
	}
	o = optionsFor(t, "participants ABC --fight-id 7")
	if _, err := c.execute(o); err != nil || detailCalls.Load() != 2 {
		t.Fatalf("expected cache miss on new revision: calls=%d err=%v", detailCalls.Load(), err)
	}
}

func TestConflictingPlayerDetails(t *testing.T) {
	for _, roles := range []string{
		`"tanks":[{"id":10}],"dps":[{"id":10}]`,
		`"dps":[{"id":10,"specs":[{"spec":"Fire"}]},{"id":10,"specs":[{"spec":"Frost"}]}]`,
	} {
		raw := []byte(`{"playerDetails":{"data":{"playerDetails":{` + roles + `}}}}`)
		if _, err := parsePlayerDetails(raw); err == nil || errorResult(err)["error"] != "malformed_upstream_data" {
			t.Fatalf("accepted conflicting details: %s", roles)
		}
	}
}

func TestParticipantsMalformedNotCached(t *testing.T) {
	c := synthetic(t, func(_ int, q string, _ object) (int, string) {
		switch q {
		case reportQuery:
			return 2, testReport
		case playerDetailsQuery:
			return 2, `"playerDetails":{"data":{"playerDetails":null}}`
		}
		return 2, ""
	})
	if err := c.initCache(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer c.db.Close()

	o := optionsFor(t, "participants ABC --fight-id 7")
	if r, err := c.execute(o); err == nil || r != nil || errorResult(err)["error"] != "malformed_upstream_data" {
		t.Fatalf("expected malformed_upstream_data, got r=%v err=%v", r, err)
	}
	var count int
	if err := c.db.QueryRow("SELECT COUNT(*) FROM snapshots WHERE stream='player_details:7'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("malformed playerDetails was cached: count=%d err=%v", count, err)
	}
}
