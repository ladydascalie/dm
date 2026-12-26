package pane

import "time"

// The ring budget bounds. ringDefault is the 512 KiB scrollback a pane has
// always carried; the config may ask for anything from ringMin to ringMax.
const (
	ringDefault = 512 << 10
	ringMin     = 64 << 10
	ringMax     = 8 << 20
)

// memHeadroom is the heap a pane may use above its ring: one screen, the VT
// parser and a shell's output.
const memHeadroom = 32 << 20

// flushIdle is how long a pane's output must be quiet before the parser's
// pending grapheme cluster is placed. The parser holds a cluster until the
// next rune proves it complete, so a program that writes once and waits would
// otherwise leave the last character off the grid until it writes again.
const flushIdle = 16 * time.Millisecond

// picWindow bounds how often a picture subscriber is served. A burst of output
// coalesces into one screen, so a renderer paints at most ten frames a second
// and never meets a backlog.
const picWindow = 100 * time.Millisecond

// recWindow bounds how often the record lane's coalesced heartbeat runs: the
// pending cursor, and the alternate screen's picture when it changed. It is
// shorter than picWindow because a record subscriber is a renderer drawing
// live keystrokes, not a thumbnail: at picWindow's ten frames a second an echo
// took a tenth of a second to reach the screen. A burst still coalesces to one
// record of each per window, so the cost stays bounded at one record per 16 ms
// rather than one per write chunk.
const recWindow = 16 * time.Millisecond

// scrollRing is the pane's history: a circular buffer over a fixed budget.
// Writing wraps in place, so a burst never grows the daemon's heap and no trim
// leaves a larger backing array behind. A resize copies the newest bytes into a
// fresh buffer, so the ring never holds more than its budget.
//
// Locking is the caller's: paneProc.mu guards the ring.
type scrollRing struct {
	buf []byte
	n   int // bytes held, at most len(buf)
	w   int // next byte to overwrite
}

// NewRing returns a ring that holds at most budget bytes.
func NewRing(budget int) *scrollRing {
	return &scrollRing{buf: make([]byte, budget)}
}

// Budget is the number of bytes the ring may hold.
func (r *scrollRing) Budget() int { return len(r.buf) }

// Resize gives the ring a new budget. The newest min(held, budget) bytes survive
// in a fresh buffer, oldest first: a shrink keeps the tail, a grow keeps
// everything. A budget of zero or less is refused and leaves the ring alone.
func (r *scrollRing) Resize(budget int) {
	if budget <= 0 {
		return
	}
	keep := min(r.n, budget)
	next := make([]byte, budget)
	if keep > 0 {
		size := len(r.buf)
		start := (r.w - r.n + size) % size
		start = (start + r.n - keep) % size
		end := start + keep
		if end <= size {
			copy(next, r.buf[start:end])
		} else {
			n := copy(next, r.buf[start:])
			copy(next[n:], r.buf[:end-size])
		}
	}
	r.buf, r.n, r.w = next, keep, keep%budget
}

// Write appends b, dropping the oldest bytes once the ring is full.
func (r *scrollRing) Write(b []byte) {
	size := len(r.buf)
	if size == 0 {
		return
	}
	if len(b) >= size {
		copy(r.buf, b[len(b)-size:])
		r.n, r.w = size, 0
		return
	}
	n := copy(r.buf[r.w:], b)
	r.w = (r.w + n) % size
	if rest := b[n:]; len(rest) > 0 {
		n = copy(r.buf[r.w:], rest)
		r.w = (r.w + n) % size
	}
	if r.n += len(b); r.n > size {
		r.n = size
	}
}

// Reset drops every byte the ring holds and keeps its budget. Reading the
// bytes out, rewriting the copy in place and writing it back is how the pane
// scrubs its history: the rewrite keeps the length, so every anchor into the
// stream stays aligned.
func (r *scrollRing) Reset() {
	r.n, r.w = 0, 0
}

// Len is the number of bytes held.
func (r *scrollRing) Len() int { return r.n }

// Bytes copies the ring out, oldest first. The reply owns the copy; the ring
// stays fixed.
func (r *scrollRing) Bytes() []byte {
	return r.appendTo(nil)
}

// appendTo appends the ring to dst, oldest first. A caller that keeps a
// scratch slice reuses it instead of allocating the ring again.
func (r *scrollRing) appendTo(dst []byte) []byte {
	dst = dst[:0]
	if r.n == 0 {
		return dst
	}
	size := len(r.buf)
	start := (r.w - r.n + size) % size
	end := start + r.n
	if end <= size {
		return append(dst, r.buf[start:end]...)
	}
	dst = append(dst, r.buf[start:]...)
	return append(dst, r.buf[:end-size]...)
}

// at returns the byte at logical index i, where 0 is the oldest byte held.
func (r *scrollRing) at(i int) byte {
	size := len(r.buf)
	return r.buf[(r.w-r.n+i+size)%size]
}

// indexByte returns the logical index of the first c at or after from, or -1.
func (r *scrollRing) indexByte(c byte, from int) int {
	for i := from; i < r.n; i++ {
		if r.at(i) == c {
			return i
		}
	}
	return -1
}

// slice copies logical bytes [from, to) into a new slice, oldest first.
func (r *scrollRing) slice(from, to int) []byte {
	if from < 0 {
		from = 0
	}
	if to > r.n {
		to = r.n
	}
	if from >= to {
		return []byte{}
	}
	size := len(r.buf)
	start := (r.w - r.n + from + size) % size
	out := make([]byte, to-from)
	n := copy(out, r.buf[start:])
	if n < len(out) {
		copy(out[n:], r.buf[:])
	}
	return out
}
