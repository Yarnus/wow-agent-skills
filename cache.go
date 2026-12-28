package main

import (
	"database/sql"
	"errors"
	"flag"
	"os"
	"time"
)

const expiredRanking = "fetched_at_unix_ms < ?"
const oldRevision = `revision < (SELECT max(i.revision) FROM snapshots i
 WHERE i.report=snapshots.report AND i.stream='index')`

func maintainCache(args []string) (object, error) {
	invalid := failure("invalid_input", "Use cache prune or cache clear --yes; preview either with --dry-run")
	if len(args) == 0 || (args[0] != "prune" && args[0] != "clear") {
		return nil, invalid
	}
	clear := args[0] == "clear"
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := fs.String("cache-dir", "", "WCL cache directory")
	dry := fs.Bool("dry-run", false, "count rows without deleting them")
	var yes bool
	if clear {
		fs.BoolVar(&yes, "yes", false, "confirm clearing all WCL snapshots")
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || emptyFlag(fs) || clear && !*dry && !yes {
		return nil, invalid
	}
	result := object{"status": "ok", "error": nil, "action": args[0], "dry_run": *dry, "report_rows": int64(0), "ranking_rows": int64(0)}
	failed := failure("cache_error", "Could not inspect or maintain the WCL cache")
	path, err := cachePath(*dir, "wcl.db")
	if err != nil {
		return nil, failed
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return result, nil
	} else if err != nil {
		return nil, failed
	}
	mode := "rw"
	if *dry {
		mode = "ro"
	}
	db, err := openCache(path, mode)
	if err != nil {
		return nil, failed
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return nil, failed
	}
	defer tx.Rollback()
	reports, rankings := "snapshots", "ranking_snapshots"
	var params []any
	if !clear {
		reports += " WHERE " + oldRevision
		rankings += " WHERE " + expiredRanking
		params = append(params, time.Now().Add(-rankingTTL).UnixMilli())
	}
	if result["report_rows"], err = cleanRows(tx, *dry, reports); err != nil {
		return nil, failed
	}
	// Databases created before rankings contain only report snapshots.
	var hasRankings bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='ranking_snapshots')").Scan(&hasRankings); err != nil {
		return nil, failed
	}
	if hasRankings {
		if result["ranking_rows"], err = cleanRows(tx, *dry, rankings, params...); err != nil {
			return nil, failed
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, failed
	}
	return result, nil
}

func cleanRows(tx *sql.Tx, dry bool, scope string, args ...any) (int64, error) {
	if dry {
		var n int64
		err := tx.QueryRow("SELECT count(*) FROM "+scope, args...).Scan(&n)
		return n, err
	}
	res, err := tx.Exec("DELETE FROM "+scope, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
