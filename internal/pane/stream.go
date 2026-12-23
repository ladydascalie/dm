package pane

import (
	"bytes"
	"time"

	"dm/internal/osc"
	"dm/internal/wire"

	"dm/internal/ptyspawn"
)

func (p *paneProc) readLoop() {
	buf := make([]byte, 32<<10)
	var clean, scrubbed bytes.Buffer
	filter := p.newFilter()
	ptmx, _ := p.shellProc()
	for {
		n, err := ptmx.Read(buf)
		if n > 0 {
			p.syncFilter(filter)
			clean.Reset()
			scrubbed.Reset()
			filter.Feed(buf[:n], &clean)
			// The scrub stage is the last filter: everything downstream, the
			// screen, the ring, the broadcasts and every read-back, sees
			// redacted bytes and no secret lands in scrollback.
			p.scrub.feed(clean.Bytes(), &scrubbed)
			b := append([]byte(nil), scrubbed.Bytes()...)
			if len(b) > 0 {
				p.mu.Lock()
				p.publishLocked(b)
				p.mu.Unlock()
			}
		}
		if err != nil {
			// The stream is over, so the scrub stage can let go of the bytes
			// it held back for a straddled match.
			scrubbed.Reset()
			p.scrub.flush(&scrubbed)
			if b := append([]byte(nil), scrubbed.Bytes()...); len(b) > 0 {
				p.mu.Lock()
				p.publishLocked(b)
				p.mu.Unlock()
			}
			p.mu.Lock()
			p.dead = true
			if sc, reply, ok := p.waitEndLocked(); ok {
				_ = sc.send(reply)
			}
			p.pushExitRecordLocked()
			p.broadcastLocked(wire.Msg{Type: "exit"})
			p.mu.Unlock()
			return
		}
	}
}

// newFilter builds the OSC filter with the pane's current colour pair.
func (p *paneProc) newFilter() *osc.Filter {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &osc.Filter{
		Status:  p.setStatus,
		Session: p.setSession,
		Query:   p.replyQuery,
		Reply:   p.replyTerminal,
		Cursor:  p.cursorPos,
		FG:      p.fg,
		BG:      p.bg,
	}
}

// syncFilter refreshes the filter's colour pair from the guarded fields, so a
// term-colours action reaches the next read and a long-lived filter never
// answers with a stale pair.
func (p *paneProc) syncFilter(f *osc.Filter) {
	p.mu.Lock()
	f.FG, f.BG = p.fg, p.bg
	p.mu.Unlock()
}

// publishLocked feeds one clean chunk to the screen, the ring and the
// subscribers, and arms the quiet flush. The caller holds p.mu.
//
// The stage stamp is taken here and only when a subscriber asked for it: the
// clock read and the per-subscriber copy it forces are the measurement's own
// cost, and a session nobody measures must not pay either. One read serves
// every subscriber of this chunk, so the billed cost is one clock call per
// publish rather than one per consumer.
func (p *paneProc) publishLocked(b []byte) {
	oldTransitions := p.vt.Grid().AltTransitions()
	p.vt.Write(b)
	p.ring.Write(b)
	p.produced += int64(len(b))
	p.published++
	frame := wire.Msg{Type: "bytes", Seq: p.published, Data: b}
	if p.wantsStampsLocked() {
		frame.Stamp = &wire.ChunkStamp{Seq: p.published, Produced: time.Now().UnixNano()}
	}
	p.broadcastLocked(frame)
	p.schedulePicsLocked()
	p.syncRecordsLocked()
	p.armFlushLocked()
	m := p.vt.Grid().Modes()
	if p.vt.Grid().AltTransitions() != oldTransitions {
		// An alternate-screen excursion swaps the picture and may scroll rows
		// that are not the shell's history. Drop the anchor on enter and on
		// exit: the next command's Enter records a fresh one, and a copy before
		// that falls back to the screen instead of spanning the excursion. A
		// counter notices an excursion that entered and left inside one chunk;
		// the chunk-boundary mode comparison would miss it.
		p.anchor, p.anchorSet, p.echo = 0, false, nil
		// Entering or leaving the alternate screen starts the frame history
		// empty: what the program showed before the excursion is not what it
		// shows after it.
		p.altFrames.reset()
	}
	if m != p.mode {
		p.mode = m
		alt, mouse, paste := modeInfo(m)
		p.broadcastLocked(wire.Msg{Type: "mode", Res: modeRes(alt, mouse, paste)})
	}
	// A publish that completed the wait sends its final reply here, under the
	// pane lock like every broadcast, so it lands after the bytes this
	// publish delivered and before anything produced later.
	if sc, reply, ok := p.waitEndLocked(); ok {
		_ = sc.send(reply)
	}
}

// screenReplyWindow runs the test's publish seam, if one is set: the moment
// after a picture and its count are taken and before the reply is written.
func (p *paneProc) screenReplyWindow() {
	if p.beforeScreenReply != nil {
		p.beforeScreenReply()
	}
}

// scrubPaintedLocked redacts what the pane already shows. The ring is every
// read-back and the scrollback's only copy, and the grid is the pane's
// picture; a switch-off reveal wrote the value into both, and the stream stage
// only rewrites bytes published from now on. Both are repaired here, so the
// switch toggles the picture and not only the next chunk.
//
// The clients repaint from the snapshot the caller broadcasts: their live
// terminal is their own, and a value it drew never leaves it without a
// restore. The caller holds p.mu.
func (p *paneProc) scrubPaintedLocked() {
	values := p.scrub.screenValues()
	if len(values) == 0 {
		return
	}
	ring := p.ring.Bytes()
	p.ring.Reset()
	p.ring.Write(p.scrub.scrubBytes(ring))
	// A trailing cluster is not on the grid until the quiet flush places it,
	// and a scrub that ran before it would leave the tail of a value in the
	// picture and in the snapshot the clients restore.
	p.vt.Flush()
	p.vt.Scrub(values)
	// The scrub rewrote rows the stream already carried, so the emitter starts
	// again from the redacted screen; its drop and the fresh rows go out now,
	// not on the next publish.
	p.syncRecordsLocked()
	p.broadcastLocked(wire.Msg{Type: "scrub", Target: p.id, Seq: p.published, VTSnap: p.vt.Snapshot()})
}

// armFlushLocked restarts the quiet timer. The caller holds p.mu. A timer that
// a later read superseded sees a newer generation and places nothing.
func (p *paneProc) armFlushLocked() {
	if p.flushTimer != nil {
		p.flushTimer.Stop()
	}
	p.flushGen++
	gen := p.flushGen
	p.flushTimer = time.AfterFunc(flushIdle, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.flushGen != gen {
			return
		}
		p.vt.Flush()
		// The cluster the parser held is on the grid now, so it belongs in the
		// record stream and in the frame history: no publish follows it to
		// settle either.
		p.syncRecordsLocked()
		p.captureFrameLocked()
	})
}

// evictSub counts one eviction and drops the subscriber the way its serve
// loop's cleanup would: out of the map, and out of a wait it may hold.
func (p *paneProc) evictSub(s *subConn) {
	p.subEvicted.Add(1)
	p.mu.Lock()
	delete(p.subs, s)
	p.releaseRecordsLocked()
	if p.waiter != nil && p.waiter.sc == s {
		close(p.waiter.done)
		p.waiter = nil
	}
	p.mu.Unlock()
}

// subEvictions reports how many subscribers were evicted for not reading.
func (p *paneProc) subEvictions() int64 { return p.subEvicted.Load() }

func (p *paneProc) broadcastLocked(m wire.Msg) {
	for sc := range p.subs {
		if m.Type == "bytes" && (sc.pics || sc.recs) {
			continue
		}
		out := m
		if out.Stamp != nil && !sc.stamps {
			// The opt-in is per subscriber, so the frame is stripped on the
			// way out for a conn that never asked. The copy matters: clearing
			// the pointer on the shared frame would strip it for every
			// subscriber after this one. The clock is still one read for the
			// whole publish, and no unarmed conn sees a field it did not ask
			// for.
			out.Stamp = nil
		}
		_ = sc.send(out)
	}
}

// schedulePicsLocked arms the coalesced screen push for picture subscribers.
// The caller holds p.mu. A push already pending answers every burst inside the
// window, so the timer is the rate limit and not a queue, and a pane nobody
// watches for pictures arms nothing.
func (p *paneProc) schedulePicsLocked() {
	if p.picTimer != nil {
		return
	}
	if len(p.picSubsLocked()) == 0 {
		return
	}
	p.picTimer = time.AfterFunc(picWindow, p.pushPics)
}

// subsLocked lists the subscribers that satisfy want. The caller holds p.mu.
func (p *paneProc) subsLocked(want func(*subConn) bool) []*subConn {
	out := make([]*subConn, 0, len(p.subs))
	for sc := range p.subs {
		if want(sc) {
			out = append(out, sc)
		}
	}
	return out
}

// picSubsLocked lists the subscribers that want screens. The caller holds p.mu.
func (p *paneProc) picSubsLocked() []*subConn {
	return p.subsLocked(func(sc *subConn) bool { return sc.pics })
}

// pushPics sends one screen to every picture subscriber. It takes the snapshot
// under the pane lock and hands it out off it, so a slow renderer cannot park
// the pane's pty reader. A cluster the parser still holds belongs on the
// picture, so it is flushed first, the same way the quiet timer would.
func (p *paneProc) pushPics() {
	p.mu.Lock()
	p.picTimer = nil
	subs := p.picSubsLocked()
	if len(subs) == 0 {
		p.mu.Unlock()
		return
	}
	p.vt.Flush()
	p.syncRecordsLocked()
	// A program on the alternate screen paints over the grid, so the picture it
	// settled on is the only history it has.
	p.captureFrameLocked()
	snap := p.vt.Snapshot()
	seq := p.published
	alt, mouse, paste := modeInfo(p.vt.Grid().Modes())
	p.mu.Unlock()
	m := wire.Msg{Type: "screen", Seq: seq, VTSnap: snap, Res: modeRes(alt, mouse, paste)}
	for _, sc := range subs {
		_ = sc.sendPic(m)
	}
}

// replyTerminal writes a terminal reply into the PTY, which is the app's input.
func (p *paneProc) replyTerminal(s string) {
	p.queueWrite([]byte(s), false)
}

// queueWrite hands one pty write to the writer goroutine and never blocks.
// The queue overflows only while the pty's reader is gone or suspended, and
// the frame it cannot take is exactly the frame worth dropping: a keystroke
// a suspended job will never read. The drop is counted so the cost of a
// stalled pty stays visible.
func (p *paneProc) queueWrite(b []byte, enter bool) {
	p.writer.Do(func() {
		p.writes = make(chan ptyWrite, ptyQueueDepth)
		go p.drainPtyWrites()
	})
	select {
	case p.writes <- ptyWrite{b: b, enter: enter}:
	default:
		p.ptyDropped.Add(1)
	}
}

// ptyDrops reports how many queued pty writes were dropped because the queue
// was full.
func (p *paneProc) ptyDrops() int64 { return p.ptyDropped.Load() }

// drainPtyWrites is the one goroutine that writes the pty. It takes queued
// frames in order and ignores write errors the way the serve loop always
// did: a dead pty shows up as readLoop's exit, and the process leaves with
// it, so the queue never needs a close.
func (p *paneProc) drainPtyWrites() {
	for w := range p.writes {
		ptmx := p.ptyFrame()
		if ptmx == nil {
			// The shell never started, so the frame has nowhere to go. It
			// is dropped and counted like any other frame the pty cannot
			// take.
			p.ptyDropped.Add(1)
			continue
		}
		_, _ = ptmx.Write(w.b)
		if w.enter {
			_, _ = ptmx.Write([]byte("\r"))
		}
	}
}

// ptyFrame returns the pty for one queued frame, waiting out the spawn when
// the shell has not started yet. A write can reach the daemon before the
// shell exists: the server pushes the adopted set and answers the split
// before the fork returns, so a keystroke sent right after a split would
// otherwise vanish. The wait is the spawn grace, so a pane with no shell
// still drains and drops.
func (p *paneProc) ptyFrame() ptyspawn.Pty {
	deadline := time.Now().Add(spawnGrace)
	for {
		if ptmx, _ := p.shellProc(); ptmx != nil {
			return ptmx
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
}

// wantsStampsLocked reports whether any subscriber asked for the stage stamp,
// so the pane pays one clock read per publish rather than one per subscriber.
// The caller holds p.mu.
func (p *paneProc) wantsStampsLocked() bool {
	for sc := range p.subs {
		if sc.stamps {
			return true
		}
	}
	return false
}
