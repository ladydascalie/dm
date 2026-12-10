package pane

import "dm/internal/wire"

// altFramesMax is how many distinct pictures a pane keeps for a program on the
// alternate screen. A full-screen program paints over the same grid, so the
// pane's line ring holds nothing for it; these frames are the only history such
// a pane has. The bound is per pane and is the whole point: 64 pictures at the
// pane's height, dropped oldest first, and nothing that grows with uptime.
const altFramesMax = 64

// altRing keeps the last distinct pictures an alternate-screen program painted,
// oldest first, each as the rows it showed with trailing blanks trimmed. A
// picture identical to the one before it is not a new frame: a program that
// repaints the same screen adds nothing, so a quiet program cannot push its own
// history out.
type altRing struct {
	frames [][]string
}

// reset empties the ring. Entering or leaving the alternate screen starts it
// empty: a picture from before the excursion is not what the program shows after
// it. The slots are cleared too, so a pane that left the alternate screen pins no
// picture's rows in the daemon's heap.
func (r *altRing) reset() {
	for i := range r.frames {
		r.frames[i] = nil
	}
	r.frames = r.frames[:0]
}

// add appends one picture, unless it repeats the newest one. A picture with no
// rows holds nothing to show and is not kept. Past the bound the oldest frame
// goes, and the slice is compacted in place so a pane that paints forever does
// not grow its array.
func (r *altRing) add(rows []string) {
	if len(rows) == 0 {
		return
	}
	if n := len(r.frames); n > 0 && sameRows(r.frames[n-1], rows) {
		return
	}
	r.frames = append(r.frames, rows)
	if extra := len(r.frames) - altFramesMax; extra > 0 {
		copy(r.frames, r.frames[extra:])
		r.frames = r.frames[:altFramesMax]
	}
}

// pictures returns the frames oldest first, as a fresh slice. The frames
// themselves are never written after they land, so the copy is only of the
// outer slice.
func (r *altRing) pictures() [][]string {
	out := make([][]string, len(r.frames))
	copy(out, r.frames)
	return out
}

// sameRows reports whether two pictures show the same rows.
func sameRows(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// captureFrameLocked records the picture the pane shows now, when a program holds
// the alternate screen. The rows are the visible grid's text with trailing blank
// rows trimmed, the same shape a read answer has. The caller holds p.mu.
//
// It runs where the picture is settled: after the parser's pending cluster is
// placed, on the quiet timer or a pushed picture. A picture taken on the publish
// itself is one cluster short, because the parser holds the last one until it
// knows the next rune cannot extend it.
func (p *paneProc) captureFrameLocked() {
	g := p.vt.Grid()
	if !g.Modes().AltScreen {
		return
	}
	_, rows := g.Size()
	out := make([]string, 0, rows)
	for y := 0; y < rows; y++ {
		out = append(out, g.Text(y))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	p.altFrames.add(out)
}

// actionAltFrames answers with the pictures the pane kept for its alternate
// screen, oldest first. A pane that never painted one answers empty: entering
// the screen clears the ring, so there is no frame to miss. The read path turns
// these frames into rows; the pane keeps no opinion about how many a reader
// wants.
func (p *paneProc) actionAltFrames(sc *subConn, m wire.Msg) {
	p.mu.Lock()
	frames := p.altFrames.pictures()
	p.mu.Unlock()
	_ = sc.send(wire.Msg{Type: "resp", ID: m.ID, OK: true, Frames: frames})
}
