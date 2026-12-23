package tui

// The paint path every view stands on: enter and leave the screen, and one
// frame a renderer fills and the loop writes in a single write. It is the shape
// dm's client uses in internal/client/client_model.go, not its code: that client
// owns a diffing painter over many panes, this one repaints the whole frame
// because a view's frame is a hundred rows at most.
//
// Nothing here talks to a terminal: a writer is handed in, so --once and the
// tests draw the same bytes with no tty.

import (
	"bytes"
	"fmt"
	"io"
	"strings"

	"dm/internal/cells"
	"dm/internal/segment"
)

// enterScreen and leaveScreen are the screen transitions dm's client writes
// (internal/client/client_model.go): the alternate screen, a hidden cursor, a
// cleared screen and the cursor home on the way in; the cursor back, the
// alternate screen down and an SGR reset on the way out, so the shell does not
// inherit the frame's last colour. The client also turns on mouse and bracketed
// paste there; the plan view binds neither, so this pair leaves them alone.
const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H"
	leaveScreen = "\x1b[?25h\x1b[?1049l\x1b[0m"
)

// Enter puts the terminal on the alternate screen with the cursor hidden.
func Enter(w io.Writer) error {
	_, err := io.WriteString(w, enterScreen)
	return err
}

// Leave gives the terminal back: cursor visible, main screen restored, SGR
// reset.
func Leave(w io.Writer) error {
	_, err := io.WriteString(w, leaveScreen)
	return err
}

// Screen is one screen: cols wide and rows tall, and the runs written to each
// row so far. A renderer fills it and Bytes writes it whole: a full repaint,
// never a diff. A row nothing was written to is erased, so a frame that grew
// shorter leaves no text behind.
type Screen struct {
	Cols int
	Rows int
	rows []screenRow
}

// screenRun is one run on a row: a segment the screen paints, or text the
// caller already painted and the screen writes as it is. raw is the
// discriminator; an empty segment paints nothing anyway.
type screenRun struct {
	seg segment.Seg
	raw string
}

// screenRow is one row's runs and the cells they cover, from column zero.
type screenRow struct {
	runs  []screenRun
	width int
}

// NewScreen makes an empty screen of cols by rows. A frame with no rows, or no
// columns, writes only the final reset.
func NewScreen(cols, rows int) *Screen {
	f := &Screen{Cols: max(cols, 0), Rows: max(rows, 0)}
	f.rows = make([]screenRow, f.Rows)
	return f
}

// at returns row y ready to be written at column x, filling the gap from the
// row's last cell to x with plain spaces. It returns nil when the write lies
// outside the frame: a renderer that is wrong about its geometry cannot write
// cells outside its bounds.
func (f *Screen) at(x, y int) *screenRow {
	if f == nil || x < 0 || y < 0 || y >= f.Rows || x >= f.Cols {
		return nil
	}
	r := &f.rows[y]
	if x > r.width {
		r.runs = append(r.runs, screenRun{seg: segment.Seg{Text: strings.Repeat(" ", x-r.width)}})
		r.width = x
	}
	return r
}

// Row writes segs to row y, starting at column x. A gap between the last run
// written and x is filled with plain spaces, and a run that runs past the
// frame's last column is clipped.
func (f *Screen) Row(x, y int, segs []segment.Seg) {
	r := f.at(x, y)
	if r == nil {
		return
	}
	for _, s := range segs {
		if r.width >= f.Cols {
			return
		}
		s.Text = cells.Clip(s.Text, f.Cols-r.width)
		if s.Text == "" {
			continue
		}
		r.width += cells.Cells(s.Text)
		r.runs = append(r.runs, screenRun{seg: s})
	}
}

// Raw writes text to row y, starting at column x, as it is: the text carries its
// own SGR, so the screen forces no foreground and no ground. It clips the text
// by its visible cells and writes the rest verbatim. It is how one renderer
// hands the screen a block another renderer already painted.
func (f *Screen) Raw(x, y int, text string) {
	r := f.at(x, y)
	if r == nil {
		return
	}
	text = ClipVisible(text, f.Cols-r.width)
	if text == "" {
		return
	}
	r.width += DisplayWidth(text)
	r.runs = append(r.runs, screenRun{raw: text})
}

// Bytes is the frame as the bytes of one write: every row addressed from column
// one, its runs written, an erased row where nothing was written, and one reset
// at the end. A run written by Row is painted by segment.Write, so the frame
// paints the same escapes the client does; a run written by Raw goes out as it
// came, with the escapes it already carried.
//
// Every painted row is padded to the frame's last column. A full repaint must
// overwrite the whole row: a row that painted only its shorter text would leave
// the tail of the row before it on a real terminal. The pad takes the last run's
// ground, because the cells after the text belong to the row.
func (f *Screen) Bytes() []byte {
	var buf bytes.Buffer
	if f == nil {
		return nil
	}
	for y := 0; y < f.Rows; y++ {
		fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
		if y >= len(f.rows) || len(f.rows[y].runs) == 0 {
			buf.WriteString("\x1b[2K")
			continue
		}
		for _, run := range f.rows[y].runs {
			if run.raw != "" {
				buf.WriteString(run.raw)
				continue
			}
			segment.Write(&buf, run.seg)
		}
		if pad := f.Cols - f.rows[y].width; pad > 0 {
			buf.WriteString(strings.Repeat(" ", pad))
		}
	}
	buf.WriteString("\x1b[0m")
	return buf.Bytes()
}

// Paint writes the frame to w in one write.
func (f *Screen) Paint(w io.Writer) error {
	_, err := w.Write(f.Bytes())
	return err
}
