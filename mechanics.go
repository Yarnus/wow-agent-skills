package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

//go:embed skills/wow-mechanics/references/ulatek.json
var knowledge []byte
var buildPattern = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)
var sourceHTTP = &http.Client{Timeout: 120 * time.Second}

func filename(res *http.Response) string {
	_, params, _ := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
	return params["filename"]
}
func mechanics(args []string) (object, error) {
	fail := func(reason string) (object, error) {
		return object{"status": "error", "error": reason, "mechanics": []object{}}, nil
	}
	if len(args) < 2 || args[0] != "query" {
		return fail("invalid_context")
	}
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	branch := fs.String("branch", "", "game branch")
	difficulty := fs.String("difficulty", "", "raid difficulty")
	build := fs.String("build", "", "game build")
	patch := fs.String("patch", "", "game patch")
	verify := fs.Bool("verify-sources", false, "recheck four reviewed sources")
	if fs.Parse(args[2:]) != nil || fs.NArg() != 0 || emptyFlag(fs) {
		return fail("invalid_context")
	}
	switch strings.ToLower(args[1]) {
	case "ulatek", "ula'tek", "乌拉特克":
	case "8", "8号", "boss", "last":
		return fail("ambiguous_identity")
	default:
		return fail("unsupported_identity")
	}
	*branch = strings.ToLower(*branch)
	*difficulty = strings.ToLower(*difficulty)
	if *branch != "retail" {
		return fail("unsupported_branch")
	}
	if *difficulty != "heroic" {
		return fail("difficulty_mismatch")
	}
	if *build != "" && (!buildPattern.MatchString(*build) || *patch != "") || *patch != "" && !regexp.MustCompile(`^\d+\.\d+(?:\.\d+)?$`).MatchString(*patch) {
		return fail("invalid_context")
	}
	var result object
	if json.Unmarshal(knowledge, &result) != nil {
		return fail("knowledge_unavailable")
	}
	snapshot := snapshotBuild(result)
	if snapshot == "" {
		return fail("knowledge_unavailable")
	}
	status := "snapshot_match"
	result["status"], result["error"] = "ok", nil
	if *build != snapshot {
		status = "unknown"
		result["status"], result["error"] = "degraded", "patch_applicability_unknown"
		if *build == "" && *patch == "" {
			result["error"] = "context_unknown"
		}
	}
	result["applicability"] = object{"status": status, "requested_build": optional(*build), "requested_patch": optional(*patch), "source_build": snapshot, "branch": *branch, "difficulty": *difficulty}
	if *verify {
		verifySources(result)
	}
	return result, nil
}
func snapshotBuild(result object) string {
	for _, key := range []string{"sources", "mechanics", "knowledge_gaps"} {
		list, ok := result[key].([]any)
		if !ok || len(list) == 0 {
			return ""
		}
	}
	if _, ok := result["conflicts"].([]any); !ok {
		return ""
	}
	build := ""
	for _, entry := range result["sources"].([]any) {
		source, ok := entry.(object)
		if !ok {
			return ""
		}
		if source["table"] == nil {
			continue
		}
		version, _ := source["build"].(string)
		if !buildPattern.MatchString(version) || build != "" && build != version {
			return ""
		}
		build = version
	}
	return build
}

func verifySources(result object) {
	sources := result["sources"].([]any)
	changed := make([][]string, len(sources))
	var wg sync.WaitGroup
	for i, v := range sources {
		wg.Go(func() { s := v.(object); s["verification"], changed[i] = verifySource(s) })
	}
	wg.Wait()
	matched := map[any]bool{}
	for i, v := range sources {
		s := v.(object)
		matched[s["id"]] = s["verification"] == "matched"
		if !matched[s["id"]] {
			result["status"], result["error"] = "degraded", "source_verification_failed"
		}
		if len(changed[i]) > 0 {
			result["conflicts"] = append(result["conflicts"].([]any), object{"source": s["id"], "kind": "snapshot_content_changed", "row_ids": changed[i], "resolution": "unresolved; manual review required"})
		}
	}
	for _, v := range result["mechanics"].([]any) {
		m := v.(object)
		claims := append([]any{m["fact"]}, m["strategies"].([]any)...)
		claims = append(claims, m["signals"].([]any)...)
		for _, item := range claims {
			claim := item.(object)
			ids, _ := claim["sources"].([]any)
			claim["verification"] = "unverified"
			if len(ids) == 0 {
				continue
			}
			claim["verification"] = "source_matched"
			for _, id := range ids {
				if !matched[id] {
					claim["verification"] = "unverified"
				}
			}
		}
	}
}
func verifySource(s object) (string, []string) {
	req, _ := http.NewRequest("GET", s["url"].(string), nil)
	req.Header.Set("User-Agent", "wow-mechanics/1.0")
	res, err := sourceHTTP.Do(req)
	if err != nil {
		return "fetch_failed", nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "fetch_failed", nil
	}
	table, ok := s["table"].(string)
	if !ok {
		body, err := io.ReadAll(res.Body)
		if err != nil {
			return "fetch_failed", nil
		}
		if !utf8.Valid(body) {
			return "invalid_content", nil
		}
		text := strings.Join(strings.Fields(html.UnescapeString(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(string(body), " "))), " ")
		for _, p := range s["required_passages"].([]any) {
			if !strings.Contains(text, p.(string)) {
				return "missing", nil
			}
		}
		return "matched", nil
	}
	if filename(res) != table+"."+s["build"].(string)+".csv" {
		return "build_mismatch", nil
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media != "text/csv" {
		return "invalid_content", nil
	}
	r := csv.NewReader(res.Body)
	header, err := r.Read()
	if err != nil {
		return "invalid_content", nil
	}
	header[0] = strings.TrimPrefix(header[0], "\ufeff")
	fields := []string{}
	columns := map[string]int{}
	for _, v := range s["fields"].([]any) {
		k := v.(string)
		i := slices.Index(header, k)
		if i < 0 {
			return "invalid_content", nil
		}
		fields = append(fields, k)
		columns[k] = i
	}
	slices.Sort(fields)
	hashes := s["row_hashes"].(object)
	seen := map[string]bool{}
	var changed []string
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "invalid_content", nil
		}
		id := row[columns["ID"]]
		if hashes[id] == nil {
			continue
		}
		if seen[id] {
			return "invalid_content", nil
		}
		seen[id] = true
		parts := []string{}
		for _, k := range fields {
			value := strings.ReplaceAll(row[columns[k]], "\r", "\n")
			if !utf8.ValidString(value) {
				return "invalid_content", nil
			}
			parts = append(parts, fmt.Sprintf(`"%s": %s`, k, asciiJSON(value)))
		}
		if fmt.Sprintf("%x", sha256.Sum256([]byte("{"+strings.Join(parts, ", ")+"}"))) != hashes[id] {
			changed = append(changed, id)
		}
	}
	if len(seen) != len(hashes) {
		return "missing", changed
	}
	if len(changed) > 0 {
		return "conflict", changed
	}
	return "matched", nil
}

// The reviewed hashes use json.dumps(..., sort_keys=True), including ASCII escaping.
func asciiJSON(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch {
		case r >= 127:
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04x`, unit)
			}
		case r < ' ' || r == '"' || r == '\\':
			encoded, _ := json.Marshal(string(r))
			b.Write(encoded[1 : len(encoded)-1])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
