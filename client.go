package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const apiURL = "https://www.warcraftlogs.com/api/v2/client"
const tokenURL = "https://www.warcraftlogs.com/oauth/token"
const reportQuery = `
query ReportIndex($code: String!) {
  reportData { report(code: $code, allowUnlisted: true) {
    code revision title visibility startTime endTime
    zone { id encounters { id } difficulties { id sizes } }
    masterData { gameVersion actors { id gameID name server type subType } }
    fights { id encounterID name startTime endTime kill inProgress difficulty
             keystoneLevel friendlyPlayers }
  } }
}
`
const revisionQuery = `
query ReportRevision($code: String!) {
  reportData { report(code: $code, allowUnlisted: true) { code revision } }
}
`
const eventQuery = `
query ScopedEvents($code: String!, $fightIDs: [Int], $startTime: Float!, $endTime: Float!,
                   $filterExpression: String!) {
  reportData { report(code: $code, allowUnlisted: true) { code revision
    events(fightIDs: $fightIDs, startTime: $startTime, endTime: $endTime,
           filterExpression: $filterExpression, dataType: All, limit: 10000,
           useActorIDs: true, useAbilityIDs: true, includeResources: true) {
      data nextPageTimestamp
    }
  } }
}
`

type client struct {
	http                        *http.Client
	token, code, key, clientKey string
	revision                    int
	db                          *sql.DB
	calls, hits, bytes          atomic.Int64
}

func (c *client) post(req *http.Request, out any) error {
	c.calls.Add(1)
	res, err := c.http.Do(req)
	if err != nil {
		return failure("upstream_error", "WCL transport failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode == http.StatusTooManyRequests {
			return failure("rate_limited", "WCL rate limit reached; retry later")
		}
		return failure("upstream_error", fmt.Sprintf("WCL HTTP %d; no evidence published", res.StatusCode))
	}
	dec := json.NewDecoder(res.Body)
	if dec.Decode(out) != nil || dec.Decode(new(any)) != io.EOF {
		return failure("upstream_error", "Invalid WCL response")
	}
	c.bytes.Add(dec.InputOffset())
	return nil
}

func (c *client) login() error {
	id, secret := os.Getenv("WCL_CLIENT_ID"), os.Getenv("WCL_CLIENT_SECRET")
	if id == "" && secret == "" {
		id, secret = os.Getenv("WCL_ID"), os.Getenv("WCL_SECRET")
	}
	if id == "" || secret == "" {
		return failure("missing_credentials", "Set WCL_CLIENT_ID and WCL_CLIENT_SECRET")
	}
	req, _ := http.NewRequest("POST", tokenURL, strings.NewReader("grant_type=client_credentials"))
	req.SetBasicAuth(id, secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var auth struct {
		Token string `json:"access_token"`
	}
	if err := c.post(req, &auth); err != nil {
		return err
	}
	if auth.Token == "" {
		return failure("upstream_error", "Missing OAuth token")
	}
	c.token = auth.Token
	c.clientKey = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
	c.key = fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+c.code)))
	return nil
}

func (c *client) graphql(query string, vars object, out any) error {
	b, err := json.Marshal(object{"query": query, "variables": vars})
	if err != nil {
		return failure("invalid_input", "Invalid query")
	}
	req, _ := http.NewRequest("POST", apiURL, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	var response struct {
		Errors []json.RawMessage
		Data   json.RawMessage
	}
	if err := c.post(req, &response); err != nil {
		return err
	}
	if len(response.Errors) > 0 {
		return failure("upstream_error", "WCL GraphQL request failed")
	}
	if len(response.Data) == 0 || string(response.Data) == "null" {
		return failure("malformed_upstream_data", "Missing GraphQL data")
	}
	if json.Unmarshal(response.Data, out) != nil {
		return failure("malformed_upstream_data", "Invalid WCL GraphQL response")
	}
	return nil
}

func (c *client) report(query string, vars object) (json.RawMessage, int, error) {
	vars["code"] = c.code
	var envelope struct {
		ReportData struct{ Report json.RawMessage }
	}
	if err := c.graphql(query, vars, &envelope); err != nil {
		return nil, 0, err
	}
	data := envelope.ReportData.Report
	var meta struct {
		Code     string
		Revision *int
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, 0, failure("report_inaccessible", "Report is inaccessible")
	}
	if json.Unmarshal(data, &meta) != nil || meta.Revision == nil || *meta.Revision < 0 || meta.Code != c.code && c.revision < 0 {
		return nil, 0, failure("malformed_upstream_data", "Invalid report identity or revision")
	}
	if meta.Code != c.code || c.revision >= 0 && *meta.Revision != c.revision {
		return nil, 0, failure("revision_changed", "Report Revision changed during retrieval")
	}
	return data, *meta.Revision, nil
}
func (c *client) check() error { _, _, err := c.report(revisionQuery, object{}); return err }

// Cache complete streams, never individual cursors or truncated display results.
func (c *client) initCache(dir string) error {
	db, err := cache(dir, "wcl.db")
	if err != nil {
		return err
	}
	c.db = db
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS snapshots(
 report TEXT, revision INTEGER, stream TEXT, start REAL, end REAL, payload BLOB, digest BLOB,
 PRIMARY KEY(report,revision,stream,start,end))`)
	if err != nil {
		return err
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS ranking_snapshots(
 query_hash TEXT PRIMARY KEY, fetched_at_unix_ms INTEGER, payload BLOB, digest BLOB)`)
	return err
}
func (c *client) load(stream string, start, end float64) ([]byte, float64, float64) {
	var data, digest []byte
	var lo, hi float64
	if c.db == nil {
		return nil, 0, 0
	}
	err := c.db.QueryRow(`SELECT payload,digest,start,end FROM snapshots
 WHERE report=? AND revision=? AND stream=? AND start<=? AND end>=? ORDER BY end-start LIMIT 1`, c.key, c.revision, stream, start, end).Scan(&data, &digest, &lo, &hi)
	sum := sha256.Sum256(data)
	if err != nil || !bytes.Equal(sum[:], digest) {
		return nil, 0, 0
	}
	c.hits.Add(1)
	return data, lo, hi
}
func (c *client) store(stream string, start, end float64, data []byte) {
	if c.db == nil {
		return
	}
	sum := sha256.Sum256(data)
	// An older request may finish after a newer revision was cached.
	if _, err := c.db.Exec(`INSERT OR REPLACE INTO snapshots
 SELECT ?,?,?,?,?,?,? WHERE NOT EXISTS (
 SELECT 1 FROM snapshots WHERE report=? AND revision>? AND stream='index')`,
		c.key, c.revision, stream, start, end, data, sum[:], c.key, c.revision); err != nil {
		fmt.Fprintln(os.Stderr, "WCL cache write failed")
		return
	}
	if stream == "index" {
		if _, err := c.db.Exec("DELETE FROM snapshots WHERE report=? AND revision<?", c.key, c.revision); err != nil {
			fmt.Fprintln(os.Stderr, "WCL cache prune failed")
		}
	}
}
func (c *client) indexData(verify bool) (*reportIndex, error) {
	// Pin a fresh revision for this operation, not the previous invocation.
	c.revision = -1
	var prev int
	if c.db != nil && c.db.QueryRow("SELECT max(revision) FROM snapshots WHERE report=? AND stream='index'", c.key).Scan(&prev) == nil {
		_, rev, err := c.report(revisionQuery, object{})
		if err != nil {
			return nil, err
		}
		c.revision = rev
		if b, _, _ := c.load("index", 0, 0); b != nil {
			return parseIndex(b)
		}
	}
	data, rev, err := c.report(reportQuery, object{})
	if err != nil {
		return nil, err
	}
	c.revision = rev
	idx, err := parseIndex(data)
	if err == nil && verify {
		err = c.check()
	}
	if err == nil {
		c.store("index", 0, 0, data)
	}
	return idx, err
}
func newClient(code string) *client {
	return &client{code: code, revision: -1, http: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
