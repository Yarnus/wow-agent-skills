package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) { return t(req) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

const testReport = `"visibility":"public","startTime":0,"endTime":20000,"zone":{"id":1,"encounters":[{"id":99}],"difficulties":[{"id":4,"sizes":[10]}]},"masterData":{"gameVersion":1,"actors":[{"id":10,"type":"Player"},{"id":11,"type":"Player"},{"id":12,"type":"Player"},{"id":13,"type":"Player"}]},"fights":[{"id":7,"encounterID":99,"difficulty":4,"inProgress":false,"kill":false,"startTime":1000,"endTime":20000,"friendlyPlayers":[10,11,12,13]}]`
const deaths = `[{"timestamp":2000,"type":"death","targetID":10,"feign":true},{"timestamp":8000,"type":"death","targetID":10},{"timestamp":8100,"type":"death","targetID":11},{"timestamp":8200,"type":"death","targetID":12},{"timestamp":8300,"type":"death","targetID":12}]`

func synthetic(t testing.TB, reply func(int, string, object) (int, string)) *client {
	t.Helper()
	c := newClient("ABC")
	c.key = "test"
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		var in struct {
			Query     string
			Variables object
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			return nil, err
		}
		rev, extra := reply(int(c.calls.Load()), in.Query, in.Variables)
		if extra != "" {
			extra = "," + extra
		}
		return response(fmt.Sprintf(`{"data":{"reportData":{"report":{"code":"ABC","revision":%d%s}}}}`, rev, extra)), nil
	})
	return c
}
func page(events, cursor string) string {
	return `"events":{"data":` + events + `,"nextPageTimestamp":` + cursor + `}`
}
func optionsFor(t *testing.T, args string) options {
	t.Helper()
	o, err := parseWCL(strings.Fields(args))
	if err != nil {
		t.Fatal(err)
	}
	return o
}
func TestBatchCacheAndRevision(t *testing.T) {
	var revision atomic.Int32
	revision.Store(2)
	var windows atomic.Int32
	c := synthetic(t, func(_ int, q string, v object) (int, string) {
		rev := int(revision.Load())
		switch q {
		case reportQuery:
			return rev, strings.Replace(testReport, `"actors":[`, `"actors":[{"id":99,"type":"Player"},`, 1)
		case eventQuery:
			if v["filterExpression"] == "type = 'death'" {
				return rev, page(deaths, "null")
			}
			windows.Add(1)
			return rev, page(`[{"timestamp":7950,"type":"cast","sourceID":10},{"timestamp":8000,"type":"death","targetID":10},{"timestamp":8100,"type":"death","targetID":11}]`, "null")
		}
		return rev, ""
	})
	if err := c.initCache(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer c.db.Close()
	o := optionsFor(t, "analyze ABC --fight-id 7 --actors 11,10,12,13 --before-ms 100 --after-ms 100 --limit 1")
	result, err := c.execute(o)
	if err != nil {
		t.Fatal(err)
	}
	items := result["windows"].([]object)
	if result["window_groups"] != 1 || windows.Load() != 1 || items[0]["display"].(object)["matched"] != 1 || items[1]["display"].(object)["matched"] != 2 || items[2]["status"] != "needs_selection" || items[3]["status"] != "no_death" {
		t.Fatal("incorrect window grouping or classification")
	}
	for i, item := range items {
		actors := item["actors"].([]object)
		if len(actors) != 1 || actors[0]["actor_id"] != o.ids[i] {
			t.Errorf("%s: expected only actor %d, got %v", item["status"], o.ids[i], actors)
		}
	}
	if items[1]["death_classification"].(object)["excluded_feign_count"] != 1 {
		t.Fatal("feign included")
	}
	sub := optionsFor(t, "events ABC --fight-id 7 --start-ms 7950.1 --end-ms 8050 --actor-id 10")
	result, err = c.execute(sub)
	if err != nil || c.hits.Load() != 2 || windows.Load() != 1 || result["display"].(object)["matched"] != 1 {
		t.Fatalf("cache did not clip complete stream: %v", err)
	}
	revision.Store(3)
	sub.revision = 2
	if r, err := c.execute(sub); err == nil || r != nil {
		t.Fatal("stale revision accepted")
	}
	if _, err = c.execute(o); err != nil || windows.Load() != 2 {
		t.Fatal("cache reused across revisions", err)
	}
}
func TestBatchStopsSchedulingAfterRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClient("ABC")
		release := make(chan struct{})
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			<-release
			r := response("")
			r.StatusCode = http.StatusTooManyRequests
			return r, nil
		})
		o := optionsFor(t, "analyze ABC --fight-id 7 --actors 10,11,12,13 --before-ms 10 --after-ms 10")
		f := &attempt{ID: 7, End: 20000}
		var s stream
		for i, id := range o.ids {
			f.Players = append(f.Players, participant{ID: id})
			s.Events = append(s.Events, event{Timestamp: float64(i+1) * 1000, TargetID: &id, Type: "death"})
		}
		go func() {
			result, err := c.windows(&reportIndex{}, f, s, o)
			if result != nil || err == nil || errorResult(err)["error"] != "rate_limited" {
				t.Errorf("expected rate_limited without partial results, got %v, %v", result, err)
			}
		}()
		synctest.Wait()
		if n := c.calls.Load(); n != 3 {
			close(release)
			t.Fatalf("expected three active groups, got %d", n)
		}
		release <- struct{}{} // Return one 429 while the other two groups remain blocked.
		synctest.Wait()
		close(release)
		synctest.Wait()
		if n := c.calls.Load(); n != 3 {
			t.Errorf("queued group started after 429: %d requests", n)
		}
	})
}

func TestGuardsAndPagination(t *testing.T) {
	for _, mode := range []string{"valid", "revision", "stale", "missing", "cursor", "feign", "target", "order", "filter", "selected"} {
		t.Run(mode, func(t *testing.T) {
			c := synthetic(t, func(call int, q string, v object) (int, string) {
				switch q {
				case reportQuery:
					return 2, testReport
				case revisionQuery:
					if mode == "revision" && call == 6 {
						return 3, ""
					}
					return 2, ""
				}
				if v["filterExpression"] != "" {
					switch mode {
					case "missing":
						return 2, `"events":{"data":[]}`
					case "cursor":
						return 2, page("[]", "1000")
					case "feign":
						return 2, page(`[{"timestamp":3000,"targetID":10,"type":"death","feign":null}]`, "null")
					case "target":
						return 2, page(`[{"timestamp":3000,"type":"death"}]`, "null")
					case "filter":
						return 2, page(`[{"timestamp":3000,"type":"cast"}]`, "null")
					}
					return 2, page(deaths, "null")
				}
				if v["startTime"] == float64(1000) {
					if mode == "selected" {
						return 2, page("[]", "null")
					}
					return 2, page(`[{"type":"death","timestamp":8000,"targetID":10}]`, "8100")
				}
				if mode == "order" {
					return 2, page(`[{"type":"cast","timestamp":8001}]`, "null")
				}
				return 2, page(`[{"type":"cast","timestamp":8200,"sourceID":10}]`, "null")
			})
			o := optionsFor(t, "death-window ABC --fight-id 7 --actor-id 10 --death 1 --expected-revision 2 --expected-death-timestamp 8000 --limit 1")
			if mode == "stale" {
				o.timestamp++
			}
			r, err := c.execute(o)
			if mode == "valid" {
				if err != nil || r["display"].(object)["matched"] != 2 || len(r["events"].([]event)) != 1 {
					t.Fatal("pagination before truncation", err)
				}
			} else if err == nil || r != nil {
				t.Fatal("invalid evidence published")
			}
			if mode == "stale" && c.calls.Load() != 3 {
				t.Fatal("stale selection fetched events")
			}
		})
	}
}
func TestIndependentWindowsAndAnnotations(t *testing.T) {
	const two = `[{"timestamp":2000,"type":"death","targetID":10},{"timestamp":8000,"type":"death","targetID":11}]`
	var fetched atomic.Int32
	c := synthetic(t, func(_ int, q string, v object) (int, string) {
		switch q {
		case reportQuery:
			return 2, testReport
		case eventQuery:
			if v["filterExpression"] != "" {
				return 2, page(two, "null")
			}
			fetched.Add(1)
			id, stamp := 10, 2000
			if v["startTime"] == float64(7900) {
				id, stamp = 11, 8000
			}
			return 2, page(fmt.Sprintf(`[{"timestamp":%d,"type":"death","targetID":%d,"abilityGameID":17}]`, stamp, id), "null")
		}
		return 2, ""
	})
	o := optionsFor(t, "analyze ABC --fight-id 7 --actors 11,10 --before-ms 100 --after-ms 100 --spells")
	result, err := c.execute(o)
	if err != nil || result["window_groups"] != 2 || fetched.Load() != 2 {
		t.Fatal("expected two independent groups", err)
	}
	before, _ := json.Marshal(result["windows"])
	mockSources(t, func(*http.Request) (*http.Response, error) { return nil, fmt.Errorf("offline") })
	annotate(result, t.TempDir())
	after, _ := json.Marshal(result["windows"])
	if string(before) != string(after) || result["status"] != "degraded" || len(result["localization"].(object)["results"].([]object)) != 1 {
		t.Fatal("failed annotation must preserve evidence and deduplicate IDs")
	}
}

func TestWCLErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, code string
	}{
		{429, "private", "rate_limited"},
		{503, "private", "upstream_error"},
		{200, `{"data":{"reportData":{"report":null}}}`, "report_inaccessible"},
		{200, `{"errors":[{"message":"private"}]}`, "upstream_error"},
	} {
		c := newClient("ABC")
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			res := response(tc.body)
			res.StatusCode = tc.status
			return res, nil
		})
		_, _, err := c.report(reportQuery, object{})
		if err == nil {
			t.Fatal("expected WCL failure")
		}
		result := errorResult(err)
		if result["error"] != tc.code || strings.Contains(result["message"].(string), "private") || result["coverage"].(object)["query_complete"] != false {
			t.Fatal(result)
		}
	}
}

func TestAgentContract(t *testing.T) {
	c := synthetic(t, func(_ int, q string, _ object) (int, string) {
		switch q {
		case reportQuery:
			return 2, testReport
		case eventQuery:
			return 2, page("[]", "null")
		}
		return 2, ""
	})
	r, err := c.execute(optionsFor(t, "index https://CN.WarcraftLogs.com/reports/ABC"))
	if err != nil {
		t.Fatal(err)
	}
	if code, ok := r["error"]; !ok || code != nil || r["applicability"].(object)["branch"] != "retail" {
		t.Error("invalid index schema")
	}
	if _, err = c.execute(optionsFor(t, "death-window ABC --fight-id 7 --actor-id 10 --death 1")); err == nil || errorResult(err)["error"] != "invalid_selection" {
		t.Error("accepted explicit non-existent death")
	}
	raw := strings.Replace(testReport, `"fights":[`, `"fights":[{"id":8,"inProgress":true},`, 1)
	if _, err = parseIndex([]byte("{" + raw + "}")); err != nil {
		t.Error("in-progress fight without times blocked the index")
	}
}

func TestDecimalFlags(t *testing.T) {
	o := optionsFor(t, "events ABC --fight-id 010 --actor-id 010 --spell-id 017 --start-ms 1 --end-ms 2")
	if o.fight != 10 || o.actor != 10 || o.spell != 17 {
		t.Fatalf("non-decimal IDs: %+v", o)
	}
}

func TestZeroRevisionGuard(t *testing.T) {
	rev := 0
	c := synthetic(t, func(_ int, q string, _ object) (int, string) {
		switch q {
		case reportQuery:
			return rev, testReport
		case eventQuery:
			return rev, page(deaths, "null")
		}
		return rev, ""
	})
	o := optionsFor(t, "death-window ABC --fight-id 7 --actor-id 10 --death 1 --expected-revision 0 --expected-death-timestamp 8000")
	if _, err := c.execute(o); err != nil {
		t.Fatal(err)
	}
	o.timestamp++
	if _, err := c.execute(o); err == nil || errorResult(err)["error"] != "invalid_selection" {
		t.Fatal("ignored death timestamp at revision zero")
	}
	rev++
	if _, err := c.execute(o); err == nil || errorResult(err)["error"] != "revision_changed" {
		t.Fatal("ignored revision zero")
	}
}

func TestEventCursorBoundary(t *testing.T) {
	for _, cursor := range []string{"1500", "1600"} {
		c := synthetic(t, func(call int, _ string, _ object) (int, string) {
			next := "null"
			if call == 1 {
				next = cursor
			}
			return 1, page(fmt.Sprintf(`[{"timestamp":1600,"type":"damage","amount":%d}]`, call), next)
		})
		s, err := c.pages(7, 1000, 2000, "damage", 0)
		if cursor == "1500" {
			if err == nil || errorResult(err)["error"] != "malformed_upstream_data" || c.calls.Load() != 1 {
				t.Fatal("accepted cursor before last event")
			}
		} else if err != nil || len(s.Events) != 2 {
			t.Fatal("lost same-timestamp events", err)
		}
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, input := range []string{
		"participants ABC --fight-id 7 --expected-revision -1",
		"participants ABC --fight-id 0x10",
		"events ABC --fight-id 7 --start-ms 0 --end-ms +Inf",
		"events ABC --fight-id 7 --start-ms 0 --end-ms 1 --spell-id 0",
		"events ABC --fight-id 7 --start-ms 0 --end-ms 1 --actor-id 1 --actor-role bad",
		"events ABC --fight-id 7 --start-ms 0 --end-ms 1 --event-type=",
		"death-window ABC --fight-id 7 --actor-id 10 --death 0",
		"death-window ABC --fight-id 7 --actor-id 10 --expected-death-timestamp 0",
		"death-window ABC --fight-id 7 --actor-id 10 --expected-revision 0 --expected-death-timestamp 0",
		"death-window ABC --fight-id 7 --actor-id 10 --death 1 --expected-revision 0 --expected-death-timestamp NaN",
		"analyze ABC --fight-id 7 --actors 1,",
		"analyze ABC --fight-id 7 --actors 1 --before-ms -1",
		"index https://example.org/reports/ABC",
		"death-window ABC --fight-id 7 --actor-id 10 --expected-revision 2",
		"analyze ABC --fight-id 7 --actors 10,10",
		"events ABC --fight-id 7 --start-ms NaN --end-ms 2",
		"events ABC --fight-id 7 --start-ms 1 --end-ms 2 --event-type unknown",
		"events ABC --fight-id 7 --start-ms 1 --end-ms 2 --actor-role source",
	} {
		if _, err := parseWCL(strings.Fields(input)); err == nil {
			t.Fatal(input)
		}
	}
}
