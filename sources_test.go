package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func mockSources(t *testing.T, rt transport) {
	t.Helper()
	old := sourceHTTP
	sourceHTTP = &http.Client{Transport: rt}
	t.Cleanup(func() { sourceHTTP = old })
}
func TestSpellSnapshot(t *testing.T) {
	var calls atomic.Int32
	mockSources(t, func(req *http.Request) (*http.Response, error) {
		body := "ID,Name_lang\n17,盾\n17,盾\n116,A\n116,B\n"
		if calls.Add(1) > 1 {
			body += "bad,wrong\n"
		}
		res := response(body)
		res.Header.Set("Content-Type", "text/csv")
		res.Header.Set("Content-Disposition", `attachment; filename="SpellName.12.1.0.69587.csv"`)
		return res, nil
	})
	args := []string{"17", "116", "333", "--cache-dir", t.TempDir()}
	for i, state := range []string{"stored", "hit", "fallback", "hit"} {
		a := args
		if i == 2 {
			a = append(a, "--refresh")
		}
		r, err := spells(a)
		if err != nil || r["cache_status"] != state {
			t.Fatal(state, r, err)
		}
		items := r["results"].([]object)
		if items[0]["localized_name"] != "盾" || items[1]["match_status"] != "ambiguous" || items[2]["match_status"] != "missing" {
			t.Fatal(items)
		}
		if i == 2 && r["error"] != "invalid_upstream_data" {
			t.Fatal(r)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected network request")
	}
}
func TestMismatchedRefreshKeepsPythonSnapshot(t *testing.T) {
	dir := t.TempDir()
	payload := `{"source":"https://wago.tools/db2/SpellName/csv?locale=zhCN&build=1.2.3.4","build":"1.2.3.4","names":{"17":["original"]}}`
	if err := os.WriteFile(dir+"/1.2.3.4.zhCN.cache", []byte(fmt.Sprintf("%x\n%s", sha256.Sum256([]byte(payload)), payload)), 0600); err != nil {
		t.Fatal(err)
	}
	mockSources(t, func(*http.Request) (*http.Response, error) {
		res := response("ID,Name_lang\n17,wrong\n")
		res.Header.Set("Content-Type", "text/csv")
		res.Header.Set("Content-Disposition", "attachment; filename=SpellName.1.2.3.5.csv")
		return res, nil
	})
	args := []string{"17", "--build", "1.2.3.4", "--cache-dir", dir}
	r, _ := spells(append(args, "--refresh"))
	if r["error"] != "build_mismatch" || r["cache_status"] != "miss" {
		t.Error("mismatched build stored", r)
	}
	r, _ = spells(args)
	if r["cache_status"] != "hit" || r["results"].([]object)[0]["localized_name"] != "original" {
		t.Fatal("lost good snapshot", r)
	}
}

func TestMechanicsBuildFromSource(t *testing.T) {
	old := knowledge
	t.Cleanup(func() { knowledge = old })
	knowledge = []byte(strings.ReplaceAll(string(old), "12.1.0.69587", "12.1.0.99999"))
	r, _ := mechanics(strings.Fields("query ulatek --branch Retail --difficulty Heroic --build 12.1.0.99999"))
	if r["status"] != "ok" {
		t.Fatal("did not use source build", r["error"])
	}
	knowledge = []byte(strings.Replace(string(old), `"build": "12.1.0.69587"`, `"build": "12.1.0.99999"`, 1))
	r, _ = mechanics(strings.Fields("query ulatek --branch retail --difficulty heroic"))
	if r["error"] != "knowledge_unavailable" {
		t.Fatal("mixed source builds accepted")
	}
}

func TestVerifiedMechanics(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			mockSources(t, func(req *http.Request) (*http.Response, error) {
				if !strings.HasPrefix(req.URL.Path, "/db2/") {
					return response("<p>For Heroic: Team 1 takes 1/3/5 and Team 2 takes 2/4/6.</p>"), nil
				}
				table := strings.Split(req.URL.Path, "/")[2]
				b, err := os.ReadFile("tests/fixtures/mechanics/" + table + ".csv")
				if err != nil {
					return nil, err
				}
				body := string(b)
				if conflict {
					body = strings.ReplaceAll(body, "On Heroic difficulty", "On Normal difficulty")
				}
				res := response(body)
				res.Header.Set("Content-Type", "text/csv")
				res.Header.Set("Content-Disposition", `attachment; filename="`+table+`.12.1.0.69587.csv"`)
				return res, nil
			})
			r, err := mechanics(strings.Fields("query ulatek --branch retail --difficulty heroic --build 12.1.0.69587 --verify-sources"))
			if err != nil {
				t.Fatal(err)
			}
			if conflict {
				if r["error"] != "source_verification_failed" || len(r["conflicts"].([]any)) == 0 {
					t.Fatal("expected conflict")
				}
			} else if r["status"] != "ok" {
				t.Fatal(r["sources"])
			}
		})
	}
}
func TestInvalidContextAndInputs(t *testing.T) {
	for _, args := range [][]string{{"--build", ""}, {"--patch", ""}, {"--patch", "12.1", "--build", "12.1.0.69587"}} {
		r, _ := mechanics(append(strings.Fields("query ulatek --branch retail --difficulty heroic"), args...))
		if r["error"] != "invalid_context" {
			t.Errorf("invalid context accepted: %v", args)
		}
	}
	r, _ := mechanics(strings.Fields("query ulatek --branch retail --difficulty heroic"))
	if r["error"] != "context_unknown" || r["status"] != "degraded" {
		t.Fatal("missing version should not imply a match")
	}
	for _, input := range []string{`[]`, `[{"spell_id":0}]`, `[{"spell_id":1,"original_name":null}]`, `[{"spell_id":1,"unknown":1}]`} {
		path := t.TempDir() + "/items"
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if spellInputs(path, nil) != nil {
			t.Fatal(input)
		}
	}
}
