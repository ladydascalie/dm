package rail

import (
	"hash/fnv"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/theme"
)

const (
	// windowChrome is the cells a window row spends before its label: the
	// two-space indent, the fold caret and the space after it. Every run of the
	// row's tail pays its rent against them.
	windowChrome = 4
	// gitFieldCols is one git field column: a sign and up to five cells, so a
	// four digit count reads as itself and a longer one as a whole unit.
	gitFieldCols = 6
	// gitFieldCells is both columns together.
	gitFieldCells = 2 * gitFieldCols
	// gitMarkCells is the width of the git mark cell between the field and the
	// air. It is the cell the hit test answers.
	gitMarkCells = 1
	// gitAirCells is the one cell of air between the mark and the state.
	gitAirCells = 1
	// rowGapCells is the one cell between a row's left run and its right run,
	// so a label never touches the run beside it.
	rowGapCells = 1
	// paneChrome is the cells a pane row spends before its name: four cells of
	// indent, the agent mark and the space after it.
	paneChrome = 6
	// thinRowCells is the most a thin rail row composes: the bar, the agent
	// mark, the git cell, the state and the badge. A narrower rail paints the
	// first cells of that order, in the order thinCells names.
	thinRowCells = 5
)

// gitMarkRot is how far the mark's rest colour walks from the bar accent toward
// the rail's ground. The hue survives at this distance, so the mark reads as the
// rail's own accent, and its value drops enough that the counts still lead. The
// pointer takes the glyph back to full accent and an open float inverts it.
const gitMarkRot = 0.7

// folderName is the default window label for a directory: its last path
// element, with the filesystem root spelled out. It mirrors paths.FolderName,
// which rail cannot import without pulling the session filesystem into the
// paint layer.
func folderName(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	base := filepath.Base(dir)
	if base == "/" || base == "." || base == string(filepath.Separator) {
		return "root"
	}
	return base
}

// RailFolder is the folder a window line shows for a pane: its path below the
// repository root, the folder's own name when the pane sits at the root, and
// the folder name alone outside git, so every pane still names a folder.
func RailFolder(cwd, root string) string {
	if cwd == "" {
		return ""
	}
	cwd = filepath.Clean(cwd)
	if root == "" {
		return folderName(cwd)
	}
	root = filepath.Clean(root)
	if cwd == root {
		return folderName(root)
	}
	rel, err := filepath.Rel(root, cwd)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return folderName(cwd)
	}
	return filepath.ToSlash(rel)
}

// RailAccentSlot returns the accent slot a name prefers. FNV-1a is the seed;
// the mix step matters because its low bits repeat for names of equal length,
// and both a workspace id and a project name are short.
func RailAccentSlot(name string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	x := h.Sum32()
	x ^= x >> 16
	x *= 0x7feb352d
	x ^= x >> 15
	x *= 0x846ca68b
	x ^= x >> 16
	return int(x % uint32(len(theme.DefaultTheme().Accents)))
}

// RailAccentFree returns the first slot no name has taken yet, walked from a
// name's preferred slot around the theme's palette. It does not mark the slot:
// a caller that pins the name marks it, and a caller that only asks leaves the
// map alone.
func RailAccentFree(used map[int]bool, name string) int {
	slots := len(theme.DefaultTheme().Accents)
	pref := RailAccentSlot(name)
	for i := 0; i < slots; i++ {
		slot := (pref + i) % slots
		if !used[slot] {
			return slot
		}
	}
	return pref
}

// RailAccentColour is the theme colour for an accent slot. A slot outside
// the theme, such as one a hand-edited state file carried, falls back to the
// dim rail colour instead of indexing past the palette. The switcher paints
// the same pinned slot, so both painters share the guard.
func RailAccentColour(th theme.Theme, slot int) theme.RGB {
	if slot < 0 || slot >= len(th.Accents) {
		return th.Palette.RailDim
	}
	return th.Accents[slot]
}

// railGitCount formats a line count for the git field: up to four digits read
// as themselves, and past that a whole unit, k then M then G, rounded to the
// nearest one. A count that rounds up to a thousand of its unit moves to the
// next unit, so 999999 reads 1M and never 1000k. Past 999G there is no bigger
// unit, so a count that large keeps G.
func railGitCount(n int) string {
	if n < 0 {
		n = 0
	}
	if n < 10000 {
		return strconv.Itoa(n)
	}
	units := []struct {
		div    int
		suffix string
	}{{1000, "k"}, {1000000, "M"}, {1000000000, "G"}}
	for _, u := range units {
		v := (n + u.div/2) / u.div
		if u.suffix == "G" {
			// G is the last unit, so a count of a thousand G or more clamps to
			// 999G: the column stays six cells wide rather than growing a
			// seventh for a number no reader can use.
			if v > 999 {
				v = 999
			}
			return strconv.Itoa(v) + u.suffix
		}
		if v < 1000 {
			return strconv.Itoa(v) + u.suffix
		}
	}
	return strconv.Itoa(n)
}

// padCells pads s on the right to n cells, so a signed count starts in the same
// cell whether it is one digit or five.
func padCells(s string, n int) string {
	if c := cells.Cells(s); c < n {
		return s + strings.Repeat(" ", n-c)
	}
	return s
}

// railGitField is the git field of a window row: two fixed columns of six
// cells, added lines then removed, each left aligned from its sign so every
// plus sits in one cell and every minus in another. A column with nothing to
// show is six cells of air, never a zero.
func railGitField(th theme.Theme, it RailItem) []segment.Seg {
	p := th.Palette
	add := segment.Seg{Text: strings.Repeat(" ", gitFieldCols), FG: p.RailDim}
	del := segment.Seg{Text: strings.Repeat(" ", gitFieldCols), FG: p.RailDim}
	if it.Added > 0 {
		add = segment.Seg{Text: padCells("+"+railGitCount(it.Added), gitFieldCols), FG: p.RailDiffAdd}
	}
	if it.Deleted > 0 {
		del = segment.Seg{Text: padCells("-"+railGitCount(it.Deleted), gitFieldCols), FG: p.RailDiffDel}
	}
	return []segment.Seg{add, del}
}

// gitMarkQuiet is the quiet accent a git mark rests in.
func gitMarkQuiet(p theme.Palette) theme.RGB {
	return mixRGB(p.BarAccent, p.RailBG, gitMarkRot)
}

// mixRGB walks one colour toward another by rot, the way hintbar derives its
// pipe tone.
func mixRGB(from, to theme.RGB, rot float64) theme.RGB {
	walk := func(a, b int) int {
		return int(math.Round(float64(a) + (float64(b)-float64(a))*rot))
	}
	return theme.RGB{R: walk(from.R, to.R), G: walk(from.G, to.G), B: walk(from.B, to.B)}
}
