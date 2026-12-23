package planview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"dm/internal/plan"
)

type fleetGroup struct {
	name  string
	touch time.Time
	err   string
}

func fleetGroups(model plan.FleetModel) []fleetGroup {
	groups := map[string]fleetGroup{}
	for _, enc := range model.Encounters {
		g := groups[enc.Name]
		g.name = enc.Name
		if enc.LastTouch.After(g.touch) {
			g.touch = enc.LastTouch
		}
		if enc.Err != "" {
			g.err = enc.Err
		}
		groups[enc.Name] = g
	}
	for _, row := range model.Rows {
		g := groups[row.Encounter]
		g.name = row.Encounter
		if row.LastTouch.After(g.touch) {
			g.touch = row.LastTouch
		}
		groups[row.Encounter] = g
	}
	out := make([]fleetGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].touch.Equal(out[j].touch) {
			return out[i].touch.After(out[j].touch)
		}
		return out[i].name < out[j].name
	})
	return out
}

// fleetSectionCounts totals the units behind each section. A folded row stands
// for every unit it hides, so the count is the work, not the line count.
func fleetSectionCounts(items []fleetItem) map[int]int {
	counts := map[int]int{}
	for _, it := range items {
		n := 1
		if it.summary {
			n = it.count
		}
		counts[fleetSectionOf(it.status)] += n
	}
	return counts
}

func fleetSectionOf(status string) int {
	switch status {
	case "working":
		return fleetSectionWorking
	case "blocked", "unreadable":
		return fleetSectionBlocked
	case "failed":
		return fleetSectionFailed
	// rejected is terminal: the unit ran its gate, the gate said no, and there is
	// nothing left for the operator to run, so it reads as settled.
	case "done", "canceled", "rejected":
		return fleetSectionSettled
	default:
		return fleetSectionReady
	}
}

// fleetItems orders the screen: sections top to bottom, and inside a section the
// freshest unit first, so the newest work of every encounter leads together.
func fleetItems(model plan.FleetModel, expanded map[string]bool) []fleetItem {
	var items []fleetItem
	for section, def := range fleetSectionDefs {
		var in []fleetItem
		if def.folded {
			in = fleetFoldedItems(model, section, expanded)
		} else {
			for _, row := range model.Rows {
				if fleetSectionOf(row.Status) == section {
					in = append(in, fleetRowItem(row))
				}
			}
			if section == fleetSectionBlocked {
				in = append(in, fleetBrokenItems(model)...)
			}
		}
		sort.SliceStable(in, func(i, j int) bool {
			if in[i].lastTouch.Equal(in[j].lastTouch) {
				return in[i].encounter < in[j].encounter
			}
			return in[i].lastTouch.After(in[j].lastTouch)
		})
		items = append(items, in...)
	}
	return items
}

func fleetRowItem(row plan.FleetRow) fleetItem {
	return fleetItem{
		row:       row,
		encounter: row.Encounter,
		label:     row.ID,
		status:    row.Status,
		lastTouch: fleetRowTouch(row),
	}
}

// fleetRowTouch is when the unit itself moved. A state that recorded no
// timestamp falls back to the encounter's touch, which is the newest it can know.
func fleetRowTouch(row plan.FleetRow) time.Time {
	if row.UnitTouch.IsZero() {
		return row.LastTouch
	}
	return row.UnitTouch
}

// fleetFoldKey names one encounter's fold in one section, so FAILED and SETTLED
// open and close independently.
func fleetFoldKey(encounter string, section int) string {
	return fmt.Sprintf("%s\x00%d", encounter, section)
}

// fleetFoldCursorKey names the row the cursor lands on after a fold toggle: the
// first item of the same encounter in the same section, which is the summary
// that replaced the units or the first unit it revealed.
func fleetFoldCursorKey(items []fleetItem, it fleetItem) string {
	section := fleetSectionOf(it.status)
	for _, other := range items {
		if other.encounter == it.encounter && fleetSectionOf(other.status) == section {
			return fleetItemKey(other)
		}
	}
	return ""
}

// fleetFoldedItems folds one encounter's units of a section into one row. A
// failed round keeps its verdict in the state forever: the fix that answers it
// is a later unit, so a listed failure would read as work still outstanding.
func fleetFoldedItems(model plan.FleetModel, section int, expanded map[string]bool) []fleetItem {
	byEncounter := map[string][]plan.FleetRow{}
	var order []string
	for _, row := range model.Rows {
		if fleetSectionOf(row.Status) != section {
			continue
		}
		if _, ok := byEncounter[row.Encounter]; !ok {
			order = append(order, row.Encounter)
		}
		byEncounter[row.Encounter] = append(byEncounter[row.Encounter], row)
	}
	var items []fleetItem
	for _, name := range order {
		rows := byEncounter[name]
		if expanded[fleetFoldKey(name, section)] {
			for _, row := range rows {
				items = append(items, fleetRowItem(row))
			}
			continue
		}
		items = append(items, fleetItem{
			encounter: name,
			label:     name,
			status:    fleetSectionDefs[section].foldStat,
			summary:   true,
			fold:      fleetFoldKey(name, section),
			live:      fleetEncounterLive(model, name),
			count:     len(rows),
			lastTouch: fleetNewestTouch(rows),
		})
	}
	return items
}

// fleetBrokenItems names every encounter the fleet could not read. There is no
// unit to hang the error on, so the row carries the encounter's name.
func fleetBrokenItems(model plan.FleetModel) []fleetItem {
	var items []fleetItem
	for _, g := range fleetGroups(model) {
		if g.err == "" {
			continue
		}
		items = append(items, fleetItem{
			encounter: g.name,
			label:     g.name,
			status:    "unreadable",
			broken:    true,
			err:       g.err,
			lastTouch: g.touch,
		})
	}
	return items
}

// fleetEncounterLive reports whether the encounter still has a unit in play: a
// lane running, a blocked unit, or a unit ready to start. Settled and failed
// units are neither, so a fold over them can say nothing is live.
func fleetEncounterLive(model plan.FleetModel, encounter string) bool {
	for _, row := range model.Rows {
		if row.Encounter != encounter {
			continue
		}
		switch fleetSectionOf(row.Status) {
		case fleetSectionWorking, fleetSectionBlocked, fleetSectionReady:
			return true
		}
	}
	return false
}

func fleetNewestTouch(rows []plan.FleetRow) time.Time {
	var newest time.Time
	for _, row := range rows {
		if at := fleetRowTouch(row); at.After(newest) {
			newest = at
		}
	}
	return newest
}

func (m fleetViewModel) items() []fleetItem {
	return fleetItems(m.model, m.expanded)
}

func fleetFirstKey(model plan.FleetModel, expanded map[string]bool) string {
	for _, it := range fleetItems(model, expanded) {
		if !it.summary {
			return fleetItemKey(it)
		}
	}
	if items := fleetItems(model, expanded); len(items) > 0 {
		return fleetItemKey(items[0])
	}
	return ""
}

// fleetPreview reads the selected lane's pane, or its report when the lane is
// gone. It is called once per refresh tick, never from a key handler.
func fleetPreview(ctx context.Context, session Session, backend string, model plan.FleetModel, key string) (text, header, errText string) {
	row, ok := fleetRowByKey(model, key)
	if !ok {
		return "", "", ""
	}
	report := fleetReportText(model, row)
	if row.Pane == "" {
		if report != "" {
			return report, "report " + row.ID + " · not live",
				"no live lane: the report stands in for the pane"
		}
		return "", "no live lane", "no live lane and no report"
	}
	h, err := session.open(backend)
	if err == nil {
		readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, readErr := h.Read(readCtx, row.Pane)
		cancel()
		if readErr == nil {
			return out, "lane " + row.Pane, ""
		}
		err = readErr
	}
	if report != "" {
		return report, "report " + row.ID + " · not live",
			"lane unreadable, the report stands in for the pane: " + err.Error()
	}
	return "", "lane " + row.Pane, err.Error()
}

func fleetRowByKey(model plan.FleetModel, key string) (plan.FleetRow, bool) {
	for _, row := range model.Rows {
		if fleetRowKey(row) == key {
			return row, true
		}
	}
	return plan.FleetRow{}, false
}

func fleetReportText(model plan.FleetModel, row plan.FleetRow) string {
	path := fleetReportPath(model, row)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func fleetReportPath(model plan.FleetModel, row plan.FleetRow) string {
	for _, enc := range model.Encounters {
		if enc.Name == row.Encounter || filepath.Base(filepath.Dir(enc.Path)) == row.Encounter {
			return filepath.Join(filepath.Dir(enc.Path), "reports", row.ID+".md")
		}
	}
	return ""
}

func fleetLane(row plan.FleetRow) string {
	lane := row.Minion
	if row.Role != "" {
		if lane != "" {
			lane += " "
		}
		lane += row.Role
	}
	if lane == "" {
		return "-"
	}
	return lane
}
