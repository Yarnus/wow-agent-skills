package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const spellURL = "https://wago.tools/db2/SpellName/csv?locale=zhCN"

type spellInput struct {
	ID       int     `json:"spell_id"`
	Original *string `json:"original_name"`
}
type names map[string][]string

func spellInputs(input string, ids []string) []spellInput {
	var items []spellInput
	if input == "" {
		for _, arg := range ids {
			id, err := strconv.Atoi(arg)
			if err != nil || id <= 0 {
				return nil
			}
			items = append(items, spellInput{ID: id})
		}
		return items
	}
	if len(ids) != 0 {
		return nil
	}
	var data []byte
	var err error
	if input == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(input)
	}
	var rows []map[string]json.RawMessage
	if err != nil || !utf8.Valid(data) || json.Unmarshal(data, &rows) != nil {
		return nil
	}
	for _, row := range rows {
		var item spellInput
		if json.Unmarshal(row["spell_id"], &item.ID) != nil || item.ID <= 0 {
			return nil
		}
		if name, ok := row["original_name"]; ok {
			if json.Unmarshal(name, &item.Original) != nil || item.Original == nil {
				return nil
			}
			delete(row, "original_name")
		}
		if len(row) != 1 {
			return nil
		}
		items = append(items, item)
	}
	return items
}
func fetchNames(source string) (names, string, string) {
	req, _ := http.NewRequest("GET", source, nil)
	req.Header.Set("User-Agent", "wow-localization/1.0")
	res, err := sourceHTTP.Do(req)
	if err != nil {
		return nil, "", "upstream_error"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, "", "upstream_error"
	}
	const bad = "invalid_upstream_data"
	file := filename(res)
	build := strings.TrimSuffix(strings.TrimPrefix(file, "SpellName."), ".csv")
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if file != "SpellName."+build+".csv" || !buildPattern.MatchString(build) || media != "text/csv" {
		return nil, "", bad
	}
	reader := csv.NewReader(res.Body)
	header, err := reader.Read()
	if err != nil || len(header) != 2 || strings.TrimPrefix(header[0], "\ufeff") != "ID" || header[1] != "Name_lang" {
		return nil, "", bad
	}
	result := names{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || !utf8.ValidString(row[1]) {
			return nil, "", bad
		}
		id, err := strconv.ParseUint(row[0], 10, 63)
		if err != nil || id == 0 {
			return nil, "", bad
		}
		key := strconv.FormatUint(id, 10)
		name := strings.TrimSpace(row[1])
		if name != "" && !slices.Contains(result[key], name) {
			result[key] = append(result[key], name)
		}
	}
	if len(result) == 0 {
		return nil, "", bad
	}
	return result, build, ""
}

// Import an existing validated Python snapshot once, avoiding a full Wago download.
func legacyNames(path, source, requested string) (names, string) {
	var envelope struct {
		Data struct {
			Source, Build string
			Names         names
		}
		SHA256 string
	}
	b, err := os.ReadFile(path + ".cache")
	if os.IsNotExist(err) {
		b, err = os.ReadFile(path + ".json")
		if err != nil || json.Unmarshal(b, &envelope) != nil || envelope.SHA256 == "" {
			return nil, ""
		}
	} else {
		digest, payload, ok := bytes.Cut(b, []byte("\n"))
		if err != nil || !ok || string(digest) != fmt.Sprintf("%x", sha256.Sum256(payload)) || json.Unmarshal(payload, &envelope.Data) != nil {
			return nil, ""
		}
	}
	d := envelope.Data
	if d.Source != source || !buildPattern.MatchString(d.Build) || requested != "" && d.Build != requested || len(d.Names) == 0 {
		return nil, ""
	}
	for k, values := range d.Names {
		n, err := strconv.Atoi(k)
		if err != nil || n <= 0 || strconv.Itoa(n) != k || len(values) == 0 {
			return nil, ""
		}
		for j, name := range values {
			if strings.TrimSpace(name) == "" || slices.Contains(values[:j], name) {
				return nil, ""
			}
		}
	}
	if envelope.SHA256 == "" {
		return d.Names, d.Build
	}
	// Older JSON envelopes hash the sorted Python representation.
	keys := make([]string, 0, len(d.Names))
	for k := range d.Names {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	fmt.Fprintf(h, `{"build": %s, "names": {`, asciiJSON(d.Build))
	for i, k := range keys {
		if i > 0 {
			io.WriteString(h, ", ")
		}
		fmt.Fprintf(h, `"%s": [`, k)
		for j, name := range d.Names[k] {
			if j > 0 {
				io.WriteString(h, ", ")
			}
			io.WriteString(h, asciiJSON(name))
		}
		io.WriteString(h, "]")
	}
	fmt.Fprintf(h, `}, "source": %s}`, asciiJSON(source))
	if fmt.Sprintf("%x", h.Sum(nil)) != envelope.SHA256 {
		return nil, ""
	}
	return d.Names, d.Build
}
func readNames(db *sql.DB, source string, items []spellInput) (names, string) {
	if db == nil {
		return nil, ""
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, ""
	}
	defer tx.Rollback()
	var build string
	if tx.QueryRow("SELECT build FROM snapshot WHERE source=?", source).Scan(&build) != nil || !buildPattern.MatchString(build) {
		return nil, ""
	}
	result := names{}
	for _, item := range items {
		key := strconv.Itoa(item.ID)
		var data []byte
		var values []string
		err := tx.QueryRow("SELECT names FROM spells WHERE id=?", key).Scan(&data)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil || json.Unmarshal(data, &values) != nil || len(values) == 0 {
			return nil, ""
		}
		result[key] = values
	}
	return result, build
}
func writeNames(db *sql.DB, source, build string, data names) bool {
	if db == nil {
		return false
	}
	tx, err := db.Begin()
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS snapshot(source TEXT,build TEXT);CREATE TABLE IF NOT EXISTS spells(id INTEGER PRIMARY KEY,names BLOB);DELETE FROM snapshot;DELETE FROM spells`); err != nil {
		return false
	}
	if _, err = tx.Exec("INSERT INTO snapshot VALUES (?,?)", source, build); err != nil {
		return false
	}
	stmt, err := tx.Prepare("INSERT INTO spells VALUES (?,?)")
	if err != nil {
		return false
	}
	defer stmt.Close()
	for id, values := range data {
		b, _ := json.Marshal(values)
		if _, err = stmt.Exec(id, b); err != nil {
			return false
		}
	}
	return tx.Commit() == nil
}
func spells(args []string) (object, error) {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("spells", flag.ContinueOnError)
	input := fs.String("input", "", "input JSON array or -")
	dir := fs.String("cache-dir", filepath.Join(home, ".cache", "wow-localization"), "cache directory")
	refresh := fs.Bool("refresh", false, "refresh Wago snapshot")
	build := fs.String("build", "", "requested build")
	n := 0
	for n < len(args) && !strings.HasPrefix(args[n], "-") {
		n++
	}
	invalid := object{"status": "error", "error": "invalid_input", "results": []object{}}
	if fs.Parse(args[n:]) != nil || emptyFlag(fs) || *build != "" && !buildPattern.MatchString(*build) {
		return invalid, nil
	}
	items := spellInputs(*input, append(slices.Clone(args[:n]), fs.Args()...))
	if len(items) == 0 {
		return invalid, nil
	}
	source, key := spellURL, "default"
	if *build != "" {
		source += "&build=" + *build
		key = *build
	}
	key += ".zhCN"
	db, _ := cache(*dir, key+".db")
	if db != nil {
		defer db.Close()
	}
	data, actual := readNames(db, source, items)
	if *build != "" && actual != *build {
		data, actual = nil, ""
	}
	state, reason := "hit", ""
	if data == nil {
		data, actual = legacyNames(filepath.Join(*dir, key), source, *build)
		if data != nil && !writeNames(db, source, actual, data) {
			state, reason = "write_failed", "cache_write_failed"
		}
	}
	if data == nil || *refresh {
		fresh, version, failure := fetchNames(source)
		reason = failure
		if failure != "" {
			state = "fallback"
			if data == nil {
				state = "miss"
			}
		} else if *build != "" && *build != version {
			data, actual, state = fresh, version, "miss"
		} else {
			data, actual = fresh, version
			state = "stored"
			if *refresh {
				state = "refreshed"
			}
			if !writeNames(db, source, actual, data) {
				state, reason = "write_failed", "cache_write_failed"
			}
		}
	}
	applicability := "matched"
	switch {
	case actual == "":
		applicability = "unknown"
	case *build == "":
		applicability = "not_requested"
	case *build != actual:
		applicability = "mismatch"
		if reason == "" {
			reason = "build_mismatch"
		}
	}
	results := []object{}
	for _, item := range items {
		key := strconv.Itoa(item.ID)
		values := data[key]
		name, display, match := "", key, "missing"
		if item.Original != nil && *item.Original != "" {
			display = *item.Original
		}
		switch {
		case data == nil:
			match = "upstream_error"
		case len(values) > 1:
			match = "ambiguous"
		case len(values) == 1:
			name, display, match = values[0], values[0], "matched"
		}
		results = append(results, object{"spell_id": item.ID, "original_name": item.Original, "localized_name": optional(name), "display_name": display, "locale": "zhCN", "build": optional(actual), "source": source, "match_status": match, "build_status": applicability})
	}
	status := "ok"
	if reason != "" {
		status = "degraded"
		if data == nil {
			status = "error"
		}
	}
	return object{"status": status, "error": optional(reason), "cache_status": state, "results": results}, nil
}
