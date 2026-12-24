// Package pet holds the pet screen creatures: one small pixel-art set per pane
// state, the half-block cell encoder that paints it on a terminal, and an
// ASCII fallback face. The package is pure: it imports only the standard
// library, keeps no state and touches nothing outside itself.
package pet

import "time"

const (
	// CellsW is the creature width in terminal cells.
	CellsW = 9
	// CellsH is the creature height in terminal cells. One cell carries two
	// pixels, so the pixel grid is CellsW wide and 2*CellsH tall.
	CellsH = 5
	// Interval is how long one animation frame is held.
	Interval = 400 * time.Millisecond
)

// pixelH is the pixel grid height of one frame.
const pixelH = 2 * CellsH

// on is the pixel marker a frame row uses for a lit pixel. Any other byte is
// off.
const on = '#'

// The mood words a creature is drawn in.
const (
	MoodBusy = "busy"
	MoodRest = "rest"
	MoodWant = "want"
	MoodGlad = "glad"
	MoodHurt = "hurt"
	MoodEgg  = "egg"
)

// moodByState maps a pane state word to the mood the pet draws for it. A state
// with no entry draws the egg.
var moodByState = map[string]string{
	"working": MoodBusy,
	"idle":    MoodRest,
	"blocked": MoodWant,
	"done":    MoodGlad,
	"error":   MoodHurt,
}

// Mood returns the mood word a pane state word draws: working is busy, idle is
// rest, blocked is want, done is glad and error is hurt. Any other state word,
// an empty word and a junk word draw the egg.
func Mood(state string) string {
	if m, ok := moodByState[state]; ok {
		return m
	}
	return MoodEgg
}

// Frames returns the frame count of a mood. A mood the package does not know
// answers the egg's count, which is never zero.
func Frames(mood string) int {
	return len(artFor(mood))
}

// Frame returns the frame index to show after elapsed time has run: elapsed
// divided by Interval, wrapped to the mood's frame count. A negative elapsed
// shows the first frame.
func Frame(mood string, elapsed time.Duration) int {
	if elapsed < 0 {
		return 0
	}
	return int(elapsed/Interval) % Frames(mood)
}

// Pixel reports whether the pixel at column px and row py of one frame is lit.
// The grid is CellsW wide and 2*CellsH tall, and frame wraps, so an index past
// the last frame starts again. A pixel off the grid is off. A mood the package
// does not know draws the egg.
func Pixel(mood string, frame, px, py int) bool {
	if px < 0 || px >= CellsW || py < 0 || py >= pixelH {
		return false
	}
	f := artFor(mood)
	return f[wrap(frame, len(f))][py][px] == on
}

// Cell returns the half-block rune that paints cell column cx and row cy of
// one frame: the full block when both pixels of the cell are lit, the upper
// half when only the top pixel is, the lower half when only the bottom pixel
// is, and a space when neither is. The top pixel of a cell is row 2*cy and the
// bottom pixel is row 2*cy+1. A cell off the grid is a space.
func Cell(mood string, frame, cx, cy int) rune {
	if cx < 0 || cx >= CellsW || cy < 0 || cy >= CellsH {
		return ' '
	}
	top := Pixel(mood, frame, cx, 2*cy)
	bottom := Pixel(mood, frame, cx, 2*cy+1)
	switch {
	case top && bottom:
		return '█'
	case top:
		return '▀'
	case bottom:
		return '▄'
	}
	return ' '
}

// Face returns the one line ASCII face of a mood, for a terminal on the ASCII
// glyph set. Every mood has one and no two moods share one. A mood the package
// does not know answers the egg's face.
func Face(mood string) string {
	if f, ok := faces[mood]; ok {
		return f
	}
	return faces[MoodEgg]
}

// wrap brings a frame index into the range 0 to n-1 from either side of zero.
func wrap(i, n int) int {
	i %= n
	if i < 0 {
		i += n
	}
	return i
}

// artFor returns the frames of a mood, and the egg's frames for a mood the
// package does not know, so every caller has at least one frame to draw.
func artFor(mood string) [][]string {
	if f, ok := art[mood]; ok && len(f) > 0 {
		return f
	}
	return art[MoodEgg]
}

// faces maps a mood word to its ASCII fallback face, one printable line each,
// no wider than CellsW cells.
var faces = map[string]string{
	MoodBusy: "(@_@)>",
	MoodRest: "(-_-)~",
	MoodWant: "(o_O)?",
	MoodGlad: "(^_^)v",
	MoodHurt: "(x_x)",
	MoodEgg:  "(..)",
}

// art holds the pixel art of every mood: one entry per frame, and one string
// per pixel row, top row first. Rows are CellsW bytes wide and a frame is
// 2*CellsH rows tall, with '#' for a lit pixel.
var art = map[string][][]string{
	// The egg wobbles in place: upright, then leaning left, then leaning right.
	MoodEgg: {
		{
			".........",
			"...###...",
			"..#####..",
			"..#####..",
			".#######.",
			".#######.",
			".#######.",
			"..#####..",
			"...###...",
			".........",
		},
		{
			".........",
			"..###....",
			".#####...",
			".#####...",
			"#######..",
			"#######..",
			"#######..",
			".#####...",
			"..###....",
			".........",
		},
		{
			".........",
			"....###..",
			"...#####.",
			"...#####.",
			"..#######",
			"..#######",
			"..#######",
			"...#####.",
			"....###..",
			".........",
		},
	},

	// The resting creature blinks: eyes shut, eyes open, then it breathes down
	// one row and shuts them again.
	MoodRest: {
		{
			".........",
			"..#####..",
			".#######.",
			".#######.",
			".#######.",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
		},
		{
			".........",
			"..#####..",
			".#######.",
			".#######.",
			".#.###.#.",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
		},
		{
			".........",
			".........",
			"..#####..",
			".#######.",
			".#######.",
			".#######.",
			".#######.",
			".#######.",
			"..#####..",
			".........",
		},
	},

	// The busy creature hops: crouched, rising, at the peak, then landing with
	// dust at its feet.
	MoodBusy: {
		{
			".........",
			".........",
			".........",
			".........",
			".........",
			"..#####..",
			".#.###.#.",
			".#######.",
			"..#####..",
			".........",
		},
		{
			".........",
			".........",
			".........",
			"..#####..",
			".#.###.#.",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
		},
		{
			".........",
			"..#####..",
			".#.###.#.",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
			".........",
			".........",
		},
		{
			".........",
			".........",
			".........",
			".........",
			"..#####..",
			".#.###.#.",
			".#######.",
			"..#####..",
			".........",
			".#.....#.",
		},
	},

	// The wanting creature stares with tall eyes and bounces under an
	// exclamation mark that asks for the operator.
	MoodWant: {
		{
			"....#....",
			"....#....",
			".........",
			"....#....",
			".........",
			".........",
			"..#####..",
			".#.###.#.",
			".#.###.#.",
			"..#####..",
		},
		{
			"....#....",
			"....#....",
			".........",
			"....#....",
			".........",
			"..#####..",
			".#.###.#.",
			".#.###.#.",
			"..#####..",
			".........",
		},
		{
			"....#....",
			"....#....",
			".........",
			"....#....",
			"..#####..",
			".#.###.#.",
			".#.###.#.",
			"..#####..",
			".........",
			".........",
		},
	},

	// The glad creature throws its arms up and squints with pleasure, bouncing
	// one row at a time.
	MoodGlad: {
		{
			".........",
			".#.....#.",
			"..#####..",
			"..##.##..",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
			".........",
		},
		{
			".........",
			".........",
			".#.....#.",
			"..#####..",
			"..##.##..",
			".#######.",
			".#######.",
			"..#####..",
			".........",
			".........",
		},
		{
			".........",
			".........",
			".........",
			".#.....#.",
			"..#####..",
			"..##.##..",
			".#######.",
			".#######.",
			"..#####..",
			".........",
		},
	},

	// The hurt creature lies low with X eyes and holds one frame.
	MoodHurt: {
		{
			".........",
			".........",
			".........",
			".........",
			"#.#...#.#",
			".#.....#.",
			"#.#...#.#",
			".#######.",
			"..#####..",
			".........",
		},
	},
}
