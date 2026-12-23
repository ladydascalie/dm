package planview

import (
	"dm/internal/cells"
	"dm/internal/plan"
	"dm/internal/tui"
	"strings"
)

func idWidth(s plan.Snapshot) int {
	w := 4
	for _, u := range s.Units {
		w = max(w, cells.RuneLen(displayUnitID(s, u.ID)))
	}
	for _, l := range s.Loops {
		w = max(w, cells.RuneLen(l.ID))
	}
	return w
}

// displayUnitID drops the loop prefix a generated unit's parent already names.
// A declared unit keeps its full id even when it starts with a loop id, because
// only a generated unit is listed under its loop.
func displayUnitID(s plan.Snapshot, id string) string {
	for _, l := range s.Loops {
		for _, generated := range l.Units {
			if generated == id {
				return strings.TrimPrefix(id, l.ID+"-")
			}
		}
	}
	return id
}

func whereWidth(s plan.Snapshot) int {
	w := 4
	for _, u := range s.Units {
		n := len(u.Minion)
		if u.Pane != "" {
			n += 1 + len(u.Pane)
		}
		w = max(w, min(n, 22))
	}
	return w
}

func spread(left, right string, width int) string {
	gap := width - tui.DisplayWidth(left) - tui.DisplayWidth(right)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

// window keeps the cursor visible in a fixed number of rows.
func window(lines []string, cursor, rows int) []string {
	if len(lines) <= rows {
		return lines
	}
	start := cursor - rows/2
	if start < 0 {
		start = 0
	}
	if start+rows > len(lines) {
		start = len(lines) - rows
	}
	return lines[start : start+rows]
}

func wrap(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line == "" {
			line = word
			continue
		}
		if len(line)+1+len(word) > width {
			out = append(out, line)
			line = word
			continue
		}
		line += " " + word
	}
	if line != "" {
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
