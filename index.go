package main

import (
	"encoding/json"
	"slices"
	"strconv"
)

type participant struct {
	ID     int     `json:"actor_id"`
	Name   string  `json:"name"`
	Server *string `json:"server"`
	Class  *string `json:"class"`
}
type attempt struct {
	ID         int           `json:"fight_id"`
	Encounter  int           `json:"encounter_id"`
	Name       string        `json:"name"`
	Difficulty int           `json:"difficulty_id"`
	Start      float64       `json:"start_ms"`
	End        float64       `json:"end_ms"`
	Kill       bool          `json:"kill"`
	Players    []participant `json:"participants"`
}

func (f attempt) player(id int) *participant {
	for i := range f.Players {
		if f.Players[i].ID == id {
			return &f.Players[i]
		}
	}
	return nil
}

type actor struct {
	ID              int
	Name, Type      string
	Server, SubType *string
	GameID          *int
}
type indexData struct {
	Visibility         string
	StartTime, EndTime *float64
	Zone               struct {
		ID           int
		Encounters   []struct{ ID int }
		Difficulties []struct {
			ID    int
			Sizes []int
		}
	}
	MasterData struct {
		GameVersion int
		Actors      []actor
	}
	Fights []struct {
		ID, EncounterID, Difficulty int
		Name                        string
		StartTime, EndTime          *float64
		Kill, InProgress            *bool
		KeystoneLevel               *int
		FriendlyPlayers             []int
	}
}
type reportIndex struct {
	actors         []object
	attempts       []attempt
	zone, excluded int
	start          float64
}

func parseIndex(raw []byte) (*reportIndex, error) {
	invalid := failure("malformed_upstream_data", "Invalid or unsupported Retail raid report")
	var r indexData
	if json.Unmarshal(raw, &r) != nil {
		return nil, invalid
	}
	unsupported := failure("unsupported_report", "Only public or unlisted Retail raid reports are supported")
	if r.MasterData.GameVersion != 1 || (r.Visibility != "public" && r.Visibility != "unlisted") {
		return nil, unsupported
	}
	if r.StartTime == nil || r.EndTime == nil || r.Fights == nil || r.MasterData.Actors == nil {
		return nil, invalid
	}
	difficulties, encounters := map[int]bool{}, map[int]bool{}
	raid := false
	for _, d := range r.Zone.Difficulties {
		difficulties[d.ID] = true
		raid = raid || len(d.Sizes) > 0 && slices.Max(d.Sizes) > 5
	}
	if !raid {
		return nil, unsupported
	}
	for _, e := range r.Zone.Encounters {
		encounters[e.ID] = true
	}
	idx := &reportIndex{zone: r.Zone.ID, start: *r.StartTime, actors: []object{}, attempts: []attempt{}}
	actors := map[int]actor{}
	for _, a := range r.MasterData.Actors {
		_, exists := actors[a.ID]
		if exists || a.ID <= 0 && !(a.ID == -1 && a.Type == "NPC" && a.GameID != nil && *a.GameID == 0) {
			return nil, invalid
		}
		actors[a.ID] = a
		var npc *int
		if a.Type == "NPC" && a.GameID != nil && *a.GameID != 0 {
			if *a.GameID < 0 {
				return nil, invalid
			}
			npc = a.GameID
		}
		idx.actors = append(idx.actors, object{"actor_id": a.ID, "name": a.Name, "type": a.Type, "server": a.Server, "npc_id": npc})
	}
	seen := map[int]bool{}
	for _, f := range r.Fights {
		if f.ID <= 0 || seen[f.ID] {
			return nil, invalid
		}
		seen[f.ID] = true
		if !encounters[f.EncounterID] || !difficulties[f.Difficulty] || f.InProgress == nil || *f.InProgress || f.KeystoneLevel != nil {
			idx.excluded++
			continue
		}
		if f.StartTime == nil || f.EndTime == nil || *f.StartTime < 0 || *f.StartTime > *f.EndTime || *f.EndTime > *r.EndTime-*r.StartTime {
			return nil, invalid
		}
		if f.FriendlyPlayers == nil || f.Kill == nil {
			return nil, invalid
		}
		fight := attempt{f.ID, f.EncounterID, f.Name, f.Difficulty, *f.StartTime, *f.EndTime, *f.Kill, []participant{}}
		for _, id := range f.FriendlyPlayers {
			a := actors[id]
			if a.Type != "Player" {
				return nil, invalid
			}
			fight.Players = append(fight.Players, participant{id, a.Name, a.Server, a.SubType})
		}
		idx.attempts = append(idx.attempts, fight)
	}
	return idx, nil
}
func display(n, limit int) object {
	return object{"matched": n, "returned": min(n, limit), "truncated": n > limit}
}
func coverage(scope string) object {
	return object{"scope": scope, "revision_consistent": true, "whole_attempt_events": false, "complete_bundle": false, "query_complete": true}
}
func (idx *reportIndex) result(c *client, f *attempt) object {
	identity := object{"report_code": c.code, "report_revision": c.revision}
	source := object{"provider": "Warcraft Logs", "endpoint": apiURL, "url": "https://www.warcraftlogs.com/reports/" + c.code, "time_basis": "report_relative_ms", "report_start_unix_ms": idx.start, "id_namespaces": object{"actor_id": "WCL report-local actor ID", "encounter_id": "WCL encounter ID", "abilityGameID": "WoW Spell ID", "npc_id": "WoW NPC ID", "sourceID/targetID": "WCL report-local actor ID"}}
	result := object{"status": "ok", "error": nil, "identity": identity, "source": source, "applicability": object{"branch": "retail", "zone_id": idx.zone, "build": nil}, "actors": idx.actors}
	if f != nil {
		identity["fight_id"] = f.ID
		result["attempt"] = f
		source["url"] = source["url"].(string) + "#fight=" + strconv.Itoa(f.ID)
		return result
	}
	cov := coverage("completed_raid_attempt_index")
	delete(cov, "query_complete")
	cov["excluded_fights"] = idx.excluded
	result["attempts"], result["coverage"], result["display"] = idx.attempts, cov, display(len(idx.attempts), len(idx.attempts))
	return result
}
func actorsFor(result object, ids map[int]bool, warn bool) {
	actors := []object{}
	for _, a := range result["actors"].([]object) {
		if ids[a["actor_id"].(int)] {
			actors = append(actors, a)
		}
	}
	result["actors"] = actors
	if warn {
		warnings := []string{}
		if len(actors) < len(ids) {
			warnings = append(warnings, "Some event actor IDs have no master-data identity.")
		}
		result["warnings"] = warnings
	}
}
