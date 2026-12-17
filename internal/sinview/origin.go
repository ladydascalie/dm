package sinview

// The answer map: how one painted answer row names the bytes of the record it
// came from. A click or a caret names a painted cell; the annotation anchor is
// the record's Seq and a byte offset in that record's content, and this is the
// arithmetic that turns the one into the other.
//
// The map is built with the rows it describes and cached with them, so a
// repaint at the same width costs no second pass. Nothing paints it and nothing
// writes to the log: it only answers.

import (
	"dm/internal/cells"
	"dm/internal/segment"
)

// noOrigin is the offset of a segment with no rune in the record: a marker, a
// quote prefix, a rule, a pad, or a span the renderer rewrote.
const noOrigin = -1

// answerOrigin is how one painted answer row maps back to the record it came
// from.
type answerOrigin struct {
	seq  int   // the record's Seq, -1 for a row that is not answer text
	offs []int // per painted segment in the row, the byte offset in Msg.Content of that segment's first rune, -1 where it has none
}

// answerOrigin is the origin of a row that is not answer text: no record and no
// offsets, so a click on it names nothing.
var noneOrigin = answerOrigin{seq: noOrigin}

// originAt answers the record and byte offset a painted answer cell names.
// The row is 0-based from the first transcript row, col 0-based in cells.
// ok is false when the cell names no source rune.
//
// It reads the cached rows, never the log, so it is a pure read: a cold cache
// answers false rather than building.
func (m *model) originAt(row, col int) (seq, at int, ok bool) {
	if row < 0 || col < 0 || row >= len(m.cache) || row >= len(m.cacheOrigins) {
		return 0, 0, false
	}
	o := m.cacheOrigins[row]
	if o.seq == noOrigin {
		return 0, 0, false
	}
	// Walk the row's segments by painted cell width, the way the screen lays
	// them out, until one covers the cell.
	x := 0
	for i, seg := range m.cache[row] {
		w := cells.Cells(seg.Text)
		if col < x+w {
			// The segment under the cell. One with no offset has no rune of the
			// record to name: a marker, a pad, a rule, a rewritten span.
			if i >= len(o.offs) || o.offs[i] == noOrigin {
				return 0, 0, false
			}
			return o.seq, o.offs[i] + clusterByte(seg.Text, col-x), true
		}
		x += w
	}
	return 0, 0, false
}

// clusterByte is the byte offset in text of the cluster painted at cell,
// counted from the segment's own first cell. A wide cluster owns both its
// cells, so either one names its first byte. A cell past the text answers the
// text's length.
func clusterByte(text string, cell int) int {
	b := []byte(text)
	i := 0
	for i < len(b) {
		first, w := cells.FirstClusterBytes(b[i:])
		if cell < w {
			return i
		}
		cell -= w
		i += len(first)
	}
	return i
}

// answerOriginOf is one row's origin from its painted segments and the offsets
// they came from. A row with no record names no offsets at all, so a non-answer
// row costs no slice.
func answerOriginOf(seq int, segs []segment.Seg, offs []int) answerOrigin {
	if seq == noOrigin {
		return noneOrigin
	}
	out := answerOrigin{seq: seq, offs: make([]int, len(segs))}
	copy(out.offs, offs)
	for i := len(offs); i < len(out.offs); i++ {
		out.offs[i] = noOrigin
	}
	return out
}
