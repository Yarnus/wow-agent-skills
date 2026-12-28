package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const sampleRankingsBody = `{
  "data": {
    "worldData": {
      "encounter": {
        "id": 3009,
        "name": "Ula'tek",
        "characterRankings": {
          "page": 1,
          "hasMorePages": true,
          "rankings": [
            {
              "name": "FrostOne",
              "class": "Mage",
              "spec": "Frost",
              "amount": 123456.7,
              "duration": 300000,
              "startTime": 1700000000000,
              "bracketData": 635,
              "server": {"name": "Illidan", "region": "US"},
              "guild": {"name": "TestGuild"},
              "report": {"code": "XYZ123", "fightID": 5, "startTime": 1700000000000},
              "talents": [{"id": 1}],
              "gear": [{"id": 2}]
            },
            {
              "name": "HiddenTwo",
              "class": "Mage",
              "spec": "Frost",
              "amount": 120000.0,
              "duration": 310000,
              "server": {"name": "Tarren Mill", "region": "EU"},
              "report": {"code": "a:ANON123", "fightID": 13}
            },
            {
              "name": "TooFast",
              "class": "Mage",
              "spec": "Frost",
              "amount": 150000.0,
              "duration": 180000,
              "report": {"code": "FAST99", "fightID": 1}
            }
          ]
        }
      }
    }
  }
}`

func rankingsClient(t *testing.T, status int, body string, onReq func(object)) *client {
	t.Helper()
	c := newClient("")
	c.clientKey = "test-client"
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		var in struct {
			Query     string
			Variables object
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			return nil, err
		}
		if onReq != nil {
			onReq(in.Variables)
		}
		res := response(body)
		res.StatusCode = status
		return res, nil
	})
	return c
}

func TestRankingsFilterPaginationAndCombatantInfo(t *testing.T) {
	var seenVars object
	c := rankingsClient(t, 200, sampleRankingsBody, func(v object) { seenVars = v })
	o := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --metric bossdps --partition 2 --duration-min-ms 240000 --duration-max-ms 360000 --include-combatant-info --limit 10")
	r, err := c.rankings(o)
	if err != nil {
		t.Fatal(err)
	}
	if seenVars["metric"] != "bossdps" || seenVars["partition"] != float64(2) || seenVars["includeCombatantInfo"] != true {
		t.Fatalf("unexpected variables: %v", seenVars)
	}
	if r["status"] != "ok" || r["error"] != nil {
		t.Fatalf("unexpected status: %v", r)
	}
	if r["pagination"].(object)["has_more_pages"] != true || r["pagination"].(object)["page"] != 1 {
		t.Fatalf("unexpected pagination: %v", r["pagination"])
	}
	disp := r["display"].(object)
	if disp["matched"] != 2 || disp["returned"] != 2 || disp["truncated"] != false {
		t.Fatalf("unexpected display: %v", disp)
	}
	if r["coverage"].(object)["qualified_reference_samples"] != false {
		t.Fatal("ranking candidates must not be marked qualified reference samples")
	}
	cands := r["candidates"].([]object)
	if cands[0]["report_accessible"] != true || cands[0]["report"].(object)["code"] != "XYZ123" || cands[0]["combatant_info"] == nil {
		t.Fatalf("unexpected first candidate: %v", cands[0])
	}
	if cands[1]["report_accessible"] != false || cands[1]["report"] != nil {
		t.Fatalf("anonymous report should be marked inaccessible: %v", cands[1])
	}
	if len(r["warnings"].([]string)) < 2 {
		t.Fatalf("expected inaccessible report warning: %v", r["warnings"])
	}
}

func TestRankingsTruncation(t *testing.T) {
	c := rankingsClient(t, 200, sampleRankingsBody, nil)
	o := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --limit 1")
	r, err := c.rankings(o)
	if err != nil {
		t.Fatal(err)
	}
	disp := r["display"].(object)
	if disp["matched"] != 3 || disp["returned"] != 1 || disp["truncated"] != true || len(r["candidates"].([]object)) != 1 {
		t.Fatalf("unexpected truncation metadata: %v", disp)
	}
}

func TestRankingsTTLCache(t *testing.T) {
	c := rankingsClient(t, 200, sampleRankingsBody, nil)
	if err := c.initCache(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer c.db.Close()

	o := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost")
	r1, err := c.rankings(o)
	if err != nil || c.calls.Load() != 1 || r1["cache"].(object)["hit"] != false {
		t.Fatalf("expected initial miss: calls=%d err=%v", c.calls.Load(), err)
	}
	r2, err := c.rankings(o)
	if err != nil || c.calls.Load() != 1 || r2["cache"].(object)["hit"] != true || c.hits.Load() != 1 {
		t.Fatalf("expected cache hit: calls=%d hits=%d err=%v", c.calls.Load(), c.hits.Load(), err)
	}

	// Expire cache entry manually and verify refetch.
	stale := time.Now().Add(-rankingTTL - time.Minute).UnixMilli()
	if _, err := c.db.Exec("UPDATE ranking_snapshots SET fetched_at_unix_ms=?", stale); err != nil {
		t.Fatal(err)
	}
	r3, err := c.rankings(o)
	if err != nil || c.calls.Load() != 2 || r3["cache"].(object)["hit"] != false {
		t.Fatalf("expected refetch after TTL expiry: calls=%d err=%v", c.calls.Load(), err)
	}

	// --refresh bypasses cache read.
	ref := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --refresh")
	if _, err := c.rankings(ref); err != nil || c.calls.Load() != 3 {
		t.Fatalf("expected refresh network call: calls=%d err=%v", c.calls.Load(), err)
	}

	// --no-cache skips cache read and write.
	nc := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --no-cache")
	if _, err := c.rankings(nc); err != nil || c.calls.Load() != 4 {
		t.Fatalf("expected no-cache network call: calls=%d err=%v", c.calls.Load(), err)
	}

	// Malformed payload is never stored in ranking_snapshots.
	badClient := rankingsClient(t, 200, `{"data":{"worldData":{"encounter":{"id":3009,"characterRankings":{"rankings":null}}}}}`, nil)
	if err := badClient.initCache(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer badClient.db.Close()
	if _, err := badClient.rankings(o); err == nil {
		t.Fatal("expected malformed rankings error")
	}
	var count int
	if err := badClient.db.QueryRow("SELECT COUNT(*) FROM ranking_snapshots").Scan(&count); err != nil || count != 0 {
		t.Fatalf("malformed rankings payload was cached: count=%d err=%v", count, err)
	}
}

func TestRankingsErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"rate_limited", "limit", "rate_limited", 429},
		{"graphql_error", `{"errors":[{"message":"secret"}]}`, "upstream_error", 200},
		{"missing_encounter", `{"data":{"worldData":{"encounter":null}}}`, "invalid_selection", 200},
		{"wrong_encounter", strings.Replace(sampleRankingsBody, `"id": 3009`, `"id": 3010`, 1), "malformed_upstream_data", 200},
		{"wrong_page", strings.Replace(sampleRankingsBody, `"page": 1`, `"page": 2`, 1), "malformed_upstream_data", 200},
		{"invalid_page", strings.Replace(sampleRankingsBody, `"page": 1`, `"page": 0`, 1), "malformed_upstream_data", 200},
		{"wrong_class", strings.Replace(sampleRankingsBody, `"Mage"`, `"Warrior"`, 1), "malformed_upstream_data", 200},
		{"wrong_spec", strings.Replace(sampleRankingsBody, `"Frost"`, `"Fire"`, 1), "malformed_upstream_data", 200},
		{"missing_more", strings.Replace(sampleRankingsBody, `"hasMorePages": true,`, "", 1), "malformed_upstream_data", 200},
		{"null_more", strings.Replace(sampleRankingsBody, `"hasMorePages": true`, `"hasMorePages": null`, 1), "malformed_upstream_data", 200},
		{"malformed_rankings", `{"data":{"worldData":{"encounter":{"id":3009,"characterRankings":{"hasMorePages":false,"rankings":null}}}}}`, "malformed_upstream_data", 200},
		{"missing_duration", `{"data":{"worldData":{"encounter":{"id":3009,"characterRankings":{"hasMorePages":false,"rankings":[{"class":"Mage","spec":"Frost","name":"A","amount":100}]}}}}}`, "malformed_upstream_data", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := rankingsClient(t, tc.status, tc.body, nil)
			o := optionsFor(t, "rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost")
			r, err := c.rankings(o)
			if err == nil || r != nil {
				t.Fatalf("expected error %s, got result=%v err=%v", tc.code, r, err)
			}
			res := errorResult(err)
			if res["error"] != tc.code || strings.Contains(res["message"].(string), "secret") {
				t.Fatalf("unexpected error result: %v", res)
			}
		})
	}
}

func TestRankingsNameVariantsAndLastPage(t *testing.T) {
	body := strings.NewReplacer(`"Mage"`, `"Death Knight"`, `"Frost"`, `"FROST"`, `"hasMorePages": true`, `"hasMorePages": false`).Replace(sampleRankingsBody)
	o := optionsFor(t, "rankings --encounter-id 03009 --difficulty 04 --class DeathKnight --spec Frost --limit 010")
	r, err := rankingsClient(t, 200, body, nil).rankings(o)
	if err != nil || o.limit != 10 || r["pagination"].(object)["has_more_pages"] != false {
		t.Fatalf("unexpected last page: %v, %v", r, err)
	}
}

func TestRankingsInvalidInputs(t *testing.T) {
	for _, input := range []string{
		"rankings",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage",
		"rankings --encounter-id 0 --difficulty 4 --class Mage --spec Frost",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --metric invalid",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --page 0",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --partition 0",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --duration-min-ms 300 --duration-max-ms 100",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --duration-min-ms NaN",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --duration-max-ms -1",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost --duration-max-ms +Inf",
		"rankings --encounter-id 3009 --difficulty 4 --class Mage --spec Frost extra",
	} {
		if _, err := parseWCL(strings.Fields(input)); err == nil {
			t.Fatalf("expected invalid input error for %q", input)
		}
	}
}
