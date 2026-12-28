package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func cacheClient(t *testing.T, dir string) *client {
	t.Helper()
	c := &client{key: "first", revision: 0}
	if err := c.initCache(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.db.Close() })
	return c
}

func TestAutomaticPrune(t *testing.T) {
	c := cacheClient(t, t.TempDir())
	data := []byte("payload")
	c.store("index", 0, 0, data)
	c.store("events", 0, 10, data)
	c.key = "other"
	c.store("index", 0, 0, data)
	c.key, c.revision = "first", 1
	c.store("index", 0, 0, data)
	c.revision = 0
	c.store("late", 0, 0, data)
	c.store("index", 0, 0, data)
	var n int
	if err := c.db.QueryRow("SELECT count(*) FROM snapshots").Scan(&n); err != nil || n != 2 {
		t.Fatalf("expected two current snapshots, got %d: %v", n, err)
	}
	for key, rev := range map[string]int{"first": 1, "other": 0} {
		c.key, c.revision = key, rev
		if b, _, _ := c.load("index", 0, 0); b == nil {
			t.Fatalf("missing current index for %s", key)
		}
	}
	now := time.Now()
	c.storeRanking("old", now.Add(time.Hour).UnixMilli(), []byte("future"))
	c.storeRanking("old", now.UnixMilli(), data)
	if _, _, hit := c.loadRanking("old", now.Add(rankingTTL)); !hit {
		t.Fatal("TTL boundary should still be readable")
	}
	if _, err := c.db.Exec("UPDATE ranking_snapshots SET fetched_at_unix_ms=0"); err != nil {
		t.Fatal(err)
	}
	c.storeRanking("new", now.UnixMilli(), data)
	c.storeRanking("new", 0, []byte("late"))
	var key string
	if err := c.db.QueryRow("SELECT count(*), min(query_hash) FROM ranking_snapshots").Scan(&n, &key); err != nil || n != 1 || key != "new" {
		t.Fatalf("unexpected rankings: %d %s %v", n, key, err)
	}
}

func TestReportOnlyCache(t *testing.T) {
	dir := t.TempDir()
	c := cacheClient(t, dir)
	c.store("index", 0, 0, []byte("payload"))
	if _, err := c.db.Exec("DROP TABLE ranking_snapshots"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		rows int64
	}{
		{[]string{"prune", "--dry-run"}, 0},
		{[]string{"clear", "--dry-run"}, 1},
		{[]string{"clear", "--yes"}, 1},
		{[]string{"clear", "--dry-run"}, 0},
	} {
		r, err := maintainCache(append(tc.args, "--cache-dir", dir))
		if err != nil || r["report_rows"] != tc.rows || r["ranking_rows"] != int64(0) {
			t.Fatalf("%v: %v %v", tc.args, r, err)
		}
	}
}

func TestClearRollsBackOnFailure(t *testing.T) {
	dir := t.TempDir()
	c := cacheClient(t, dir)
	c.store("index", 0, 0, []byte("payload"))
	c.storeRanking("fresh", time.Now().UnixMilli(), []byte("ranking"))
	if _, err := c.db.Exec(`CREATE TRIGGER fail_clear BEFORE DELETE ON ranking_snapshots
 BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := maintainCache([]string{"clear", "--yes", "--cache-dir", dir}); err == nil || errorResult(err)["error"] != "cache_error" {
		t.Fatal("expected cache_error")
	}
	if data, _, _ := c.load("index", 0, 0); data == nil {
		t.Fatal("partially cleared report cache")
	}
}

func TestCacheCommands(t *testing.T) {
	dir := t.TempDir()
	check := func(reports, rankings int64, args ...string) {
		t.Helper()
		r, err := run(append(append([]string{"cache"}, args...), "--cache-dir", dir))
		if err != nil || r["report_rows"] != reports || r["ranking_rows"] != rankings {
			t.Fatalf("%v: %v %v", args, r, err)
		}
	}
	check(0, 0, "prune", "--dry-run")
	if _, err := os.Stat(filepath.Join(dir, "wcl.db")); !os.IsNotExist(err) {
		t.Fatal("preview created a database")
	}
	c := cacheClient(t, dir)
	_, err := c.db.Exec(`INSERT INTO snapshots(report,revision,stream,start,end) VALUES
 ('a',0,'index',0,0),('a',0,'events',1,2),('a',2,'index',0,0),('b',0,'index',0,0);
 INSERT INTO ranking_snapshots(query_hash,fetched_at_unix_ms) VALUES ('expired',0),('fresh',?)`, time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"clear"}, {"clear", "--yes=false"}, {"prune", "--yes"}, {"unknown"}} {
		if _, err := maintainCache(append(args, "--cache-dir", dir)); err == nil || errorResult(err)["error"] != "invalid_input" {
			t.Fatalf("accepted %v", args)
		}
	}
	check(2, 1, "prune", "--dry-run")
	check(2, 1, "prune")
	check(0, 0, "prune")
	check(2, 1, "clear", "--dry-run")
	check(2, 1, "clear", "--yes")
	check(0, 0, "clear", "--dry-run")
}
