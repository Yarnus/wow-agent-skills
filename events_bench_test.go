package main

import (
	"fmt"
	"strings"
	"testing"
)

// Exercise pagination, SQLite, local filtering and display, not OAuth or live HTTP.
func BenchmarkLargeEvents(b *testing.B) {
	const pageSize, total = 10000, 50000
	pages := map[float64]string{}
	for start := 0; start < total; start += pageSize {
		var rows strings.Builder
		rows.WriteByte('[')
		for i := start; i < start+pageSize; i++ {
			if i > start {
				rows.WriteByte(',')
			}
			fmt.Fprintf(&rows, `{"timestamp":%d,"type":"damage","sourceID":%d,"targetID":99,"abilityGameID":17,"amount":12345}`, i, i%20+1)
		}
		rows.WriteByte(']')
		cursor := "null"
		if start+pageSize < total {
			cursor = fmt.Sprint(start + pageSize)
		}
		pages[float64(start)] = page(rows.String(), cursor)
	}
	for _, mode := range []string{"cold", "hit"} {
		b.Run(mode, func(b *testing.B) {
			c := synthetic(b, func(_ int, _ string, vars object) (int, string) {
				return 1, pages[vars["startTime"].(float64)]
			})
			c.revision = 1
			if err := c.initCache(b.TempDir()); err != nil {
				b.Fatal(err)
			}
			defer c.db.Close()
			f := &attempt{ID: 7, End: total}
			o := options{end: total, actor: 1, role: "source", limit: 100}
			query := func() {
				r := object{"actors": []object{{"actor_id": 1}, {"actor_id": 99}}}
				if err := c.events(r, f, o); err != nil || r["display"].(object)["matched"] != total/20 {
					b.Fatalf("unexpected event result: %v %v", r["display"], err)
				}
			}
			if mode == "hit" {
				query()
			}
			b.ReportAllocs()
			for b.Loop() {
				if mode == "cold" {
					b.StopTimer()
					if _, err := c.db.Exec("DELETE FROM snapshots"); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
				}
				query()
			}
			if (mode == "hit" && c.hits.Load() != int64(b.N)) || (mode == "cold" && c.hits.Load() != 0) {
				b.Fatal("unexpected cache behavior")
			}
		})
	}
}
