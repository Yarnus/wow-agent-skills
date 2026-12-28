package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "github.com/mattn/go-sqlite3"
)

type object = map[string]any

func cachePath(dir, file string) (string, error) {
	if dir == "" {
		home, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "wow-agent-skills")
	}
	return filepath.Abs(filepath.Join(dir, file))
}

func cache(dir, file string) (*sql.DB, error) {
	path, err := cachePath(dir, file)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	return openCache(path, "rw")
}

func openCache(path, mode string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_busy_timeout=5000&mode=" + mode}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func emptyFlag(fs *flag.FlagSet) bool {
	empty := false
	fs.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			empty = true
		}
	})
	return empty
}

func run(args []string) (object, error) {
	if len(args) > 0 {
		switch args[0] {
		case "cache":
			return maintainCache(args[1:])
		case "wcl":
			return wcl(args[1:])
		case "spells":
			return spells(args[1:])
		case "mechanics":
			return mechanics(args[1:])
		}
	}
	return nil, errors.New("usage: wow wcl {index|participants|events|deaths|death-window|analyze} REPORT [options] | wow wcl rankings [options] | wow cache {prune|clear} [options] | wow spells IDS... | wow mechanics query ulatek [options]")
}

type commandError struct{ code, message string }

func (e *commandError) Error() string    { return e.message }
func failure(code, message string) error { return &commandError{code, message} }
func errorResult(err error) object {
	code := "invalid_input"
	var detail *commandError
	if errors.As(err, &detail) {
		code = detail.code
	}
	return object{"status": "error", "error": code, "message": err.Error(), "coverage": object{"query_complete": false}}
}
func main() {
	result, err := run(os.Args[1:])
	if err != nil {
		result = errorResult(err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot encode result.")
		os.Exit(1)
	}
	if result["status"] == "error" || result["status"] == "degraded" {
		os.Exit(1)
	}
}
