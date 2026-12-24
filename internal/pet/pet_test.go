package pet

import (
	"testing"
	"time"
)

// TestMood checks every state word of the wire set against the mood it draws,
// and checks that an empty word and a junk word both draw the egg.
func TestMood(t *testing.T) {
	cases := []struct {
		state string
		want  string
	}{
		{"working", MoodBusy},
		{"idle", MoodRest},
		{"blocked", MoodWant},
		{"done", MoodGlad},
		{"error", MoodHurt},
		{"unknown", MoodEgg},
		{"", MoodEgg},
		{"nonsense", MoodEgg},
		{"busy", MoodEgg},
	}
	for _, c := range cases {
		if got := Mood(c.state); got != c.want {
			t.Fatalf("Mood(%q) = %q, want %q", c.state, got, c.want)
		}
	}
}

// allMoods is the mood set the package draws, in table order.
var allMoods = []string{MoodBusy, MoodRest, MoodWant, MoodGlad, MoodHurt, MoodEgg}

// TestArtShape checks every frame of every mood is CellsW pixels wide and
// 2*CellsH pixels tall, and that every frame lights at least one pixel.
func TestArtShape(t *testing.T) {
	for _, mood := range allMoods {
		frames := artFor(mood)
		if len(frames) < 1 {
			t.Fatalf("%s: %d frames, want at least 1", mood, len(frames))
		}
		if got := Frames(mood); got != len(frames) {
			t.Fatalf("%s: Frames = %d, want %d", mood, got, len(frames))
		}
		for i, rows := range frames {
			if len(rows) != pixelH {
				t.Fatalf("%s frame %d: %d rows, want %d", mood, i, len(rows), pixelH)
			}
			lit := 0
			for y, row := range rows {
				if len(row) != CellsW {
					t.Fatalf("%s frame %d row %d: %d pixels, want %d", mood, i, y, len(row), CellsW)
				}
				for x := 0; x < len(row); x++ {
					switch row[x] {
					case on:
						lit++
					case '.':
					default:
						t.Fatalf("%s frame %d row %d: pixel %q is neither %q nor '.'", mood, i, y, row[x], on)
					}
				}
			}
			if lit == 0 {
				t.Fatalf("%s frame %d lights no pixel", mood, i)
			}
		}
	}
}

// TestAnimatedMoods checks the moods that must move carry more than one frame.
func TestAnimatedMoods(t *testing.T) {
	for _, mood := range []string{MoodBusy, MoodRest, MoodWant, MoodGlad, MoodEgg} {
		if got := Frames(mood); got < 2 {
			t.Fatalf("%s: %d frames, want more than one", mood, got)
		}
	}
}

// TestFramesDistinct checks no two frames of one mood are the same picture.
func TestFramesDistinct(t *testing.T) {
	for _, mood := range allMoods {
		frames := artFor(mood)
		seen := map[string]int{}
		for i, rows := range frames {
			key := ""
			for _, row := range rows {
				key += row + "|"
			}
			if j, dup := seen[key]; dup {
				t.Fatalf("%s: frame %d repeats frame %d", mood, i, j)
			}
			seen[key] = i
		}
	}
}

// TestCellAgreesWithPixel checks every cell of every frame of every mood
// against the pixel pair it encodes, and counts that all four runes occur
// across the table.
func TestCellAgreesWithPixel(t *testing.T) {
	counts := map[rune]int{}
	for _, mood := range allMoods {
		for f := 0; f < Frames(mood); f++ {
			for cy := 0; cy < CellsH; cy++ {
				for cx := 0; cx < CellsW; cx++ {
					top := Pixel(mood, f, cx, 2*cy)
					bottom := Pixel(mood, f, cx, 2*cy+1)
					want := ' '
					switch {
					case top && bottom:
						want = '█'
					case top:
						want = '▀'
					case bottom:
						want = '▄'
					}
					got := Cell(mood, f, cx, cy)
					if got != want {
						t.Fatalf("%s frame %d cell (%d,%d) = %q, want %q", mood, f, cx, cy, got, want)
					}
					counts[got]++
				}
			}
		}
	}
	for _, r := range []rune{'█', '▀', '▄', ' '} {
		if counts[r] == 0 {
			t.Fatalf("rune %q occurs no cell of the table", r)
		}
	}
}

// TestFrameWraps checks the frame index wraps around the mood's frame count,
// that a negative elapsed shows the first frame, and that an elapsed of
// exactly Interval shows frame 1.
func TestFrameWraps(t *testing.T) {
	for _, mood := range allMoods {
		n := Frames(mood)
		cases := []struct {
			elapsed time.Duration
			want    int
		}{
			{0, 0},
			{Interval, 1 % n},
			{-Interval, 0},
			{-time.Second, 0},
			{Interval * time.Duration(n), 0},
			{Interval*time.Duration(n) + Interval, 1 % n},
			{Interval * 2, 2 % n},
		}
		for _, c := range cases {
			if got := Frame(mood, c.elapsed); got != c.want {
				t.Fatalf("%s: Frame(%v) = %d, want %d", mood, c.elapsed, got, c.want)
			}
		}
	}
}

// TestOutOfRange checks a cell or pixel off the grid answers a space or false
// rather than panicking, and that the frame index wraps from either side.
func TestOutOfRange(t *testing.T) {
	for _, mood := range allMoods {
		if Pixel(mood, 0, -1, 0) || Pixel(mood, 0, CellsW, 0) || Pixel(mood, 0, 0, -1) || Pixel(mood, 0, 0, pixelH) {
			t.Fatalf("%s: a pixel off the grid is lit", mood)
		}
		if got := Cell(mood, 0, -1, 0); got != ' ' {
			t.Fatalf("%s: cell left of the grid = %q", mood, got)
		}
		if got := Cell(mood, 0, CellsW, 0); got != ' ' {
			t.Fatalf("%s: cell right of the grid = %q", mood, got)
		}
		if got := Cell(mood, 0, 0, -1); got != ' ' {
			t.Fatalf("%s: cell above the grid = %q", mood, got)
		}
		if got := Cell(mood, 0, 0, CellsH); got != ' ' {
			t.Fatalf("%s: cell below the grid = %q", mood, got)
		}
		n := Frames(mood)
		if Pixel(mood, n, 0, 0) != Pixel(mood, 0, 0, 0) {
			t.Fatalf("%s: frame %d does not wrap to frame 0", mood, n)
		}
		if Pixel(mood, -1, 0, 0) != Pixel(mood, n-1, 0, 0) {
			t.Fatalf("%s: frame -1 does not wrap to frame %d", mood, n-1)
		}
	}
}

// TestUnknownMood checks a mood the package does not know behaves like the egg
// in every function.
func TestUnknownMood(t *testing.T) {
	const junk = "melancholy"
	if Frames(junk) != Frames(MoodEgg) {
		t.Fatalf("Frames(%q) = %d, want the egg count %d", junk, Frames(junk), Frames(MoodEgg))
	}
	if Face(junk) != Face(MoodEgg) {
		t.Fatalf("Face(%q) = %q, want the egg face %q", junk, Face(junk), Face(MoodEgg))
	}
	for f := 0; f < Frames(MoodEgg); f++ {
		if Frame(junk, Interval*time.Duration(f)) != Frame(MoodEgg, Interval*time.Duration(f)) {
			t.Fatalf("Frame(%q, %d) differs from the egg", junk, f)
		}
		for cy := 0; cy < CellsH; cy++ {
			for cx := 0; cx < CellsW; cx++ {
				if Cell(junk, f, cx, cy) != Cell(MoodEgg, f, cx, cy) {
					t.Fatalf("Cell(%q, %d, %d, %d) differs from the egg", junk, f, cx, cy)
				}
			}
		}
	}
}

// TestFace checks every mood has one printable ASCII line no wider than
// CellsW cells, and that no two moods share a face.
func TestFace(t *testing.T) {
	seen := map[string]string{}
	for _, mood := range allMoods {
		f := Face(mood)
		if f == "" {
			t.Fatalf("%s: empty face", mood)
		}
		if n := len([]rune(f)); n > CellsW {
			t.Fatalf("%s: face %q is %d cells, want at most %d", mood, f, n, CellsW)
		}
		for i := 0; i < len(f); i++ {
			if b := f[i]; b < 0x20 || b > 0x7e {
				t.Fatalf("%s: face %q holds byte 0x%02x, want printable ASCII only", mood, f, b)
			}
		}
		if other, dup := seen[f]; dup {
			t.Fatalf("%s and %s share the face %q", mood, other, f)
		}
		seen[f] = mood
	}
}
