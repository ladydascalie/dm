package rail

import (
	"os"
	"os/exec"
	"strings"
	"sync"

	"dm/internal/segment"
	"dm/internal/theme"
)

// ShelfMark is the mark the shelf section and the status bar's shelf chip
// paint: a stack of panes on hold. The glyph follows the resolved set, so an
// ASCII terminal gets an ASCII mark.
func ShelfMark(set theme.GlyphSet) string {
	switch set {
	case theme.GlyphNerd:
		return "\uf0c5 "
	case theme.GlyphASCII:
		return "# "
	}
	return "\u25a4 "
}

// stateRank orders the state words by how much they ask of the operator, so a
// chip can name the member that asks most: an error or a block outranks work
// in flight, and a pane that never reported ranks last, with a shell.
var stateRank = map[string]int{
	"error":   5,
	"blocked": 4,
	"working": 3,
	"idle":    2,
	"done":    1,
}

// StateRank is the rank of one state word. A word no state names ranks with an
// unknown pane, which is the bottom of the order.
func StateRank(status string) int {
	if r, ok := stateRank[status]; ok {
		return r
	}
	return 0
}

// WorstState returns the state word of the members that asks most, in the
// order the statuses arrive, and "" for no members. A pane that never reported
// contributes its empty word, which ranks last, so a shelf of plain shells
// answers "" and the caller paints the unknown mark.
func WorstState(statuses []string) string {
	worst, rank := "", -1
	for _, st := range statuses {
		if r := StateRank(st); r > rank {
			worst, rank = st, r
		}
	}
	return worst
}

// railRollup is the state a group row paints: the worst state of its members,
// with an unknown one read as no state at all, so a group of panes that never
// reported paints nothing rather than a question mark.
func railRollup(statuses []string) string {
	if worst := WorstState(statuses); worst != "unknown" {
		return worst
	}
	return ""
}

// Nerd Font icons. The font check runs once; DM_NERD=1 or 0 overrides it.
var (
	nerdOnce sync.Once
	nerdOn   bool
)

func NerdFonts() bool {
	switch os.Getenv("DM_NERD") {
	case "1":
		return true
	case "0":
		return false
	}
	nerdOnce.Do(func() {
		out, err := exec.Command("fc-list", ":family").Output()
		nerdOn = err == nil && strings.Contains(strings.ToLower(string(out)), "nerd")
	})
	return nerdOn
}

// ResolveGlyphs turns an auto set into the set the terminal can show: Nerd
// Font glyphs when the font is present, Unicode otherwise. Any other set is
// returned as it is.
func ResolveGlyphs(set theme.GlyphSet) theme.GlyphSet {
	if set != theme.GlyphAuto {
		return set
	}
	if NerdFonts() {
		return theme.GlyphNerd
	}
	return theme.GlyphUnicode
}

// StateStyle returns the mark for a status. A status the theme does not name
// falls back to the unknown style.
func StateStyle(th theme.Theme, status string) theme.StateStyle {
	if s, ok := th.States[status]; ok {
		return s
	}
	if s, ok := th.States["unknown"]; ok {
		return s
	}
	return theme.DefaultTheme().States["unknown"]
}

// RailGlyph is the state mark for a pane row and its colour: amber working,
// teal-blue idle, red blocked, green done, pink-red error, dim grey unknown.
// Every state gets a distinct icon or, without Nerd Fonts, a distinct Unicode
// glyph. The question mark marks an agent whose state has not arrived; DrawRail
// leaves the cell blank for a shell, which reports no state. A theme's glyph
// replaces both forms; an empty NerdGlyph keeps the Unicode glyph.
func RailGlyph(th theme.Theme, status string, set theme.GlyphSet) (glyph string, colour theme.RGB) {
	style := StateStyle(th, status).For(set)
	return style.Glyph, style.Colour
}

// RailMark is the mark a pane row carries: an agent icon, a shell icon, or the
// fallback agent bar. A thin rail row takes its first cell and puts the state
// glyph two cells later; the full rail's pane row takes its first cell and puts
// the name after it. Every icon here is from the Font Awesome 4 range that even
// old Nerd Font patches carry; newer code points such as the FA5 robot render
// as tofu. The pi agent is the one exception: its Nerd mark is the plain Greek
// letter pi, which every font has.
func RailMark(agent bool, app string, set theme.GlyphSet) string {
	switch {
	case agent && app == "pi" && set == theme.GlyphNerd:
		return "\u03c0 "
	case agent && set == theme.GlyphNerd:
		return "\uf135 "
	case agent && set == theme.GlyphASCII:
		return "a "
	case agent:
		return "\u258e "
	case set == theme.GlyphNerd:
		return "\uf120 "
	default:
		return "  "
	}
}

// GateMark is the badge glyph for a kind-bearing pane: one cell, so the row
// keeps its width. It is a flag, which no other rail glyph is: the ask badge is
// a question mark, the state marks are circles, a triangle, a tick and a cross,
// the git mark is a branch, the sync mark two squares and the web mark a dot. So
// a gate badge never reads as a question, and a pane can carry both. The ASCII
// set substitutes G, the way ShelfMark substitutes #.
func GateMark(set theme.GlyphSet) string {
	switch set {
	case theme.GlyphASCII:
		return "G"
	}
	return "\u2691"
}

// railStateSeg is the one state cell of a row: the theme's mark for the state
// word and its colour, or one blank cell when the row has nothing to say. An
// unknown state and a shell that never reported both paint the blank, so no
// row asks a question about a state it does not have.
func railStateSeg(th theme.Theme, status string, set theme.GlyphSet) segment.Seg {
	if status == "" || status == "unknown" {
		return segment.Seg{Text: " ", FG: th.Palette.RailDim}
	}
	glyph, colour := RailGlyph(th, status, set)
	return segment.Seg{Text: glyph, FG: colour}
}
