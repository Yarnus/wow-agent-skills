package main

import (
	"encoding/json"
	"fmt"
)

const playerDetailsQuery = `
query PlayerDetails($code: String!, $fightIDs: [Int]) {
  reportData { report(code: $code, allowUnlisted: true) {
    code revision
    playerDetails(fightIDs: $fightIDs, includeCombatantInfo: true)
  } }
}
`

type rawPlayerDetail struct {
	ID           int
	Name         string
	Server       *string
	Type         *string
	Specs        []struct {
		Spec string
	}
	MinItemLevel *float64
	MaxItemLevel *float64
}

type rawPlayerDetailsResponse struct {
	PlayerDetails struct {
		Data struct {
			PlayerDetails *struct {
				Tanks   []rawPlayerDetail
				Healers []rawPlayerDetail
				DPS     []rawPlayerDetail
			}
		}
	}
}

type resolvedDetail struct {
	role      string
	specs     []string
	itemLevel *float64
}

func (c *client) participants(result object, f *attempt, o options) error {
	key := fmt.Sprintf("player_details:%d", f.ID)
	var byID map[int]resolvedDetail
	var err error
	if cached, _, _ := c.load(key, 0, 0); cached != nil {
		byID, err = parsePlayerDetails(cached)
		if err != nil {
			return err
		}
	} else {
		raw, _, err := c.report(playerDetailsQuery, object{"fightIDs": []int{f.ID}})
		if err != nil {
			return err
		}
		byID, err = parsePlayerDetails(raw)
		if err != nil {
			return err
		}
		c.store(key, 0, 0, raw)
	}
	participants := make([]object, 0, len(f.Players))
	actorIDs := make(map[int]bool, len(f.Players))
	warnings := []string{}
	missingCount, noSpecCount, multiSpecCount := 0, 0, 0
	for _, p := range f.Players {
		actorIDs[p.ID] = true
		d, ok := byID[p.ID]
		var role, spec any
		var itemLevel *float64
		specs := []string{}
		if !ok {
			missingCount++
		} else {
			role = d.role
			specs = d.specs
			itemLevel = d.itemLevel
			if len(specs) == 0 {
				noSpecCount++
			} else {
				spec = specs[0]
				if len(specs) > 1 {
					multiSpecCount++
				}
			}
		}
		participants = append(participants, object{
			"actor_id":   p.ID,
			"name":       p.Name,
			"server":     p.Server,
			"class":      p.Class,
			"role":       role,
			"spec":       spec,
			"specs":      specs,
			"item_level": itemLevel,
		})
	}
	if missingCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d attempt participant(s) were missing from playerDetails.", missingCount))
	}
	if noSpecCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d attempt participant(s) had no spec in playerDetails.", noSpecCount))
	}
	if multiSpecCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d attempt participant(s) reported multiple specs; spec uses the first entry.", multiSpecCount))
	}
	actorsFor(result, actorIDs, false)
	matched := len(participants)
	returned := min(matched, o.limit)
	result["participants"] = participants[:returned]
	result["coverage"] = coverage("attempt_participant_details")
	result["display"] = display(matched, o.limit)
	result["warnings"] = warnings
	return nil
}

func parsePlayerDetails(raw []byte) (map[int]resolvedDetail, error) {
	bad := failure("malformed_upstream_data", "Malformed WCL playerDetails response")
	var resp rawPlayerDetailsResponse
	if json.Unmarshal(raw, &resp) != nil || resp.PlayerDetails.Data.PlayerDetails == nil {
		return nil, bad
	}
	pd := resp.PlayerDetails.Data.PlayerDetails
	out := map[int]resolvedDetail{}
	add := func(role string, items []rawPlayerDetail) error {
		for _, item := range items {
			if _, duplicate := out[item.ID]; item.ID <= 0 || duplicate {
				return bad
			}
			specs := []string{}
			for _, s := range item.Specs {
				if s.Spec != "" {
					specs = append(specs, s.Spec)
				}
			}
			var ilvl *float64
			if item.MinItemLevel != nil && item.MaxItemLevel != nil {
				if !finite(*item.MinItemLevel) || !finite(*item.MaxItemLevel) || *item.MinItemLevel < 0 || *item.MaxItemLevel < 0 {
					return bad
				}
				v := (*item.MinItemLevel + *item.MaxItemLevel) / 2
				ilvl = &v
			} else if item.MinItemLevel != nil {
				if !finite(*item.MinItemLevel) || *item.MinItemLevel < 0 {
					return bad
				}
				v := *item.MinItemLevel
				ilvl = &v
			} else if item.MaxItemLevel != nil {
				if !finite(*item.MaxItemLevel) || *item.MaxItemLevel < 0 {
					return bad
				}
				v := *item.MaxItemLevel
				ilvl = &v
			}
			out[item.ID] = resolvedDetail{role: role, specs: specs, itemLevel: ilvl}
		}
		return nil
	}
	if err := add("tank", pd.Tanks); err != nil {
		return nil, err
	}
	if err := add("healer", pd.Healers); err != nil {
		return nil, err
	}
	if err := add("dps", pd.DPS); err != nil {
		return nil, err
	}
	return out, nil
}
