package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fixtureEvents(t *testing.T, name string) []json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("tests/fixtures/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var events []json.RawMessage
	if err = json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	return events
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestObservedWindowComposition(t *testing.T) {
	observed := fixtureEvents(t, "mechanics/observed-event-shapes")
	deaths := fixtureEvents(t, "wcl/death-classification")
	raw := append(observed, deaths...)
	first, second := jsonText(t, raw[:3]), jsonText(t, raw[3:])
	deathPage := page(jsonText(t, deaths), "null")
	c := synthetic(t, func(_ int, q string, v object) (int, string) {
		switch q {
		case reportQuery:
			return 2, testReport
		case revisionQuery:
			return 2, ""
		}
		if v["filterExpression"] == "type = 'death'" {
			return 2, deathPage
		}
		if v["startTime"] == float64(2000) {
			return 2, page(first, "5000")
		}
		return 2, page(second, "null")
	})
	result, err := c.execute(optionsFor(t, "analyze ABC --fight-id 7 --actors 10 --spells"))
	if err != nil {
		t.Fatal(err)
	}
	w := result["windows"].([]object)[0]
	if w["status"] != "ok" || w["death"].(event).Timestamp != 12000 || w["coverage"].(object)["event_pagination"].(object)["pages"] != 2 {
		t.Fatal("expected a unique lethal death and two pages")
	}
	want := object{"candidate_count": 1, "excluded_feign_count": 1, "missing_feign_count": 1, "policy": "exclude_explicit_true"}
	if !reflect.DeepEqual(w["death_classification"], want) || jsonText(t, w["events"]) != jsonText(t, raw) {
		t.Fatal("classification changed the original events")
	}
	before := jsonText(t, w)
	snapshot, err := run(strings.Fields("mechanics query ulatek --branch retail --difficulty heroic --patch 12.1"))
	if err != nil || snapshot["applicability"].(object)["status"] != "unknown" {
		t.Fatal("unexpected patch applicability", err)
	}
	candidates := map[int]bool{}
	for _, m := range snapshot["mechanics"].([]any) {
		for _, s := range m.(object)["signals"].([]any) {
			signal := s.(object)
			if signal["verified_detection_rule"] != false {
				t.Fatal("candidate promoted to verified detection")
			}
			for _, id := range signal["spell_ids"].([]any) {
				candidates[int(id.(float64))] = true
			}
		}
	}
	mockSources(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != spellURL || req.UserAgent() == "" {
			return nil, fmt.Errorf("unexpected spell query")
		}
		res := response("ID,Name_lang\n1287036,剧毒撕咬\n1287265,幽魂盘卷\n1300685,灵魂绞杀者\n")
		res.Header.Set("Content-Type", "text/csv")
		res.Header.Set("Content-Disposition", "attachment; filename=SpellName.12.1.0.69587.csv")
		return res, nil
	})
	annotate(result, t.TempDir())
	got := map[int]string{}
	for _, item := range result["localization"].(object)["results"].([]object) {
		id := item["spell_id"].(int)
		if !candidates[id] || item["build_status"] != "not_requested" {
			t.Fatal("unexpected signal or inferred report build", id)
		}
		got[id] = item["localized_name"].(string)
	}
	if !reflect.DeepEqual(got, map[int]string{1287036: "剧毒撕咬", 1287265: "幽魂盘卷", 1300685: "灵魂绞杀者"}) || jsonText(t, w) != before {
		t.Fatal("annotations missing or evidence changed")
	}
}

func TestEventRangeAndRoles(t *testing.T) {
	const data = `[{"timestamp":2000,"type":"damage","sourceID":10,"abilityGameID":17},
 {"timestamp":2000.25,"type":"damage","sourceID":10,"targetID":20,"abilityGameID":17},
 {"timestamp":2000.5,"type":"damage","sourceID":10,"targetID":10,"abilityGameID":17},
 {"timestamp":2000.75,"type":"damage","sourceID":20,"targetID":10,"abilityGameID":17}]`
	for _, role := range []string{"source", "target", "either"} {
		t.Run(role, func(t *testing.T) {
			c := synthetic(t, func(_ int, q string, v object) (int, string) {
				if q == reportQuery {
					return 2, testReport
				}
				if q == revisionQuery {
					return 2, ""
				}
				if v["startTime"] != float64(2000) || v["endTime"] != float64(2001) || v["filterExpression"] != "type = 'damage' AND ability.id = 17" {
					t.Errorf("unexpected upstream scope: %v", v)
				}
				return 2, page(data, "null")
			})
			r, err := c.execute(optionsFor(t, "events ABC --fight-id 7 --start-ms 2000.25 --end-ms 2000.75 --spell-id 17 --event-type damage --actor-id 10 --actor-role "+role))
			if err != nil {
				t.Fatal(err)
			}
			var times []float64
			for _, e := range r["events"].([]event) {
				times = append(times, e.Timestamp)
			}
			want := map[string][]float64{"source": {2000.25, 2000.5}, "target": {2000.5, 2000.75}, "either": {2000.25, 2000.5, 2000.75}}
			if !reflect.DeepEqual(times, want[role]) || r["coverage"].(object)["whole_attempt_events"] != false || len(r["warnings"].([]string)) != 1 {
				t.Fatal("incorrect role or coverage", times)
			}
		})
	}
}

func TestBadEventNeverPublishesOrCachesFirstPage(t *testing.T) {
	for _, field := range []string{`"abilityGameID":18`, `"abilityGameID":null`, `"abilityGameID":-1`, `"abilityGameID":17,"sourceID":"10"`, `"abilityGameID":17,"targetID":false`} {
		t.Run(field, func(t *testing.T) {
			c := synthetic(t, func(_ int, q string, v object) (int, string) {
				if q == reportQuery {
					return 2, testReport
				}
				if q == revisionQuery {
					return 2, ""
				}
				if v["startTime"] == float64(1000) {
					return 2, page(`[{"timestamp":1001,"type":"cast","abilityGameID":17}]`, "2000")
				}
				return 2, page(`[{"timestamp":2001,"type":"cast",`+field+`}]`, "null")
			})
			if err := c.initCache(t.TempDir()); err != nil {
				t.Fatal(err)
			}
			defer c.db.Close()
			r, err := c.execute(optionsFor(t, "events ABC --fight-id 7 --start-ms 1000 --end-ms 2000.5 --spell-id 17 --limit 1"))
			if err == nil || r != nil || errorResult(err)["error"] != "malformed_upstream_data" {
				t.Fatal("bad event escaped validation", err)
			}
			var count int
			if err = c.db.QueryRow("SELECT count(*) FROM snapshots WHERE stream LIKE 'events:%'").Scan(&count); err != nil || count != 0 {
				t.Fatal("partial event stream persisted", err)
			}
		})
	}
}

func TestCredentialPairs(t *testing.T) {
	for _, key := range []string{"WCL_CLIENT_ID", "WCL_CLIENT_SECRET", "WCL_ID", "WCL_SECRET"} {
		t.Setenv(key, "")
	}
	t.Setenv("WCL_ID", "legacy")
	t.Setenv("WCL_SECRET", "private")
	c := newClient("ABC")
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		id, secret, ok := req.BasicAuth()
		if !ok || id != "legacy" || secret != "private" || req.URL.String() != tokenURL {
			t.Error("wrong OAuth pairing")
		}
		return response(`{"access_token":"token"}`), nil
	})
	if err := c.login(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WCL_CLIENT_ID", "primary")
	err := c.login()
	if err == nil || c.calls.Load() != 1 {
		t.Fatal("incomplete primary pair must not use legacy credentials")
	}
	result := errorResult(err)
	if result["error"] != "missing_credentials" || strings.Contains(jsonText(t, result), "private") {
		t.Fatal("unsafe credential failure")
	}
}
