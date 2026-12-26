package pane

import (
	"encoding/json"
	"time"

	"dm/internal/wire"
)

// recordSubsLocked lists the subscribers that want the record stream instead of
// bytes. The caller holds p.mu.
func (p *paneProc) recordSubsLocked() []*subConn {
	return p.subsLocked(func(sc *subConn) bool { return sc.recs })
}

// recorderLocked returns the pane's record emitter, attached to the grid for the
// subscriber that asked. The emitter taps the grid only while it is attached, so
// a pane nobody watches for records builds none: no tap, no sync, no frame.
func (p *paneProc) recorderLocked() *Recorder {
	if p.rec == nil {
		p.rec = NewRecorder(p.vt)
	}
	// Attach on both paths. A recorder that answers Subscribe but never taps the
	// grid sends the screen once and then nothing live, which is the silence a
	// subscriber cannot tell from a quiet pane. The attach is idempotent, so a
	// second subscriber joins the stream instead of restarting it.
	p.rec.Attach()
	return p.rec
}

// releaseRecordsLocked detaches the emitter once the last record subscriber is
// gone. The next subscriber re-attaches it and starts from the visible screen.
// The caller holds p.mu.
func (p *paneProc) releaseRecordsLocked() {
	if p.rec == nil || len(p.recordSubsLocked()) > 0 {
		return
	}
	p.rec.Detach()
}

// syncRecordsLocked settles the emitter after a write and sends what it built.
// It is the gate the spec names: with no record subscriber the pane does no
// record work at all, and this is one nil check.
func (p *paneProc) syncRecordsLocked() {
	if p.rec == nil || len(p.recordSubsLocked()) == 0 {
		return
	}
	p.rec.Sync()
	p.pushRecordsLocked()
	p.scheduleRecsLocked()
}

// takeRecordsLocked drains the emitter into wire frames, one record each. The
// caller holds p.mu.
func (p *paneProc) takeRecordsLocked() []wire.Msg {
	if p.rec == nil {
		return nil
	}
	raw := p.rec.Take()
	if len(raw) == 0 {
		return nil
	}
	frames := make([]wire.Msg, len(raw))
	for i, b := range raw {
		frames[i] = wire.Msg{Type: "record", Target: p.id, Rec: json.RawMessage(b)}
	}
	return frames
}

// pushRecordsLocked hands the emitter's records to every record subscriber, in
// stream order. The queue and its bound are the subscriber's own, so a slow one
// is evicted by the same rule as every other lane. The caller holds p.mu.
func (p *paneProc) pushRecordsLocked() {
	if p.rec == nil {
		return
	}
	frames := p.takeRecordsLocked()
	if len(frames) == 0 {
		return
	}
	for _, sc := range p.recordSubsLocked() {
		for _, m := range frames {
			_ = sc.send(m)
		}
	}
}

// exitRecord is the record stream's last record: the pane itself, so a client
// reads the end of the stream instead of waiting on a socket that will never
// speak again. It carries no seq, because it is not part of the numbered stream.
func exitRecord(id string) wire.Msg {
	return wire.Msg{Type: "record", Target: id, Rec: jsonRaw(map[string]any{
		"v": RecordVersion, "t": "exit", "pane": id,
	})}
}

// pushExitRecordLocked sends the records the pane has not sent yet, then the
// exit record. The caller holds p.mu.
func (p *paneProc) pushExitRecordLocked() {
	if p.rec == nil || len(p.recordSubsLocked()) == 0 {
		return
	}
	p.pushRecordsLocked()
	for _, sc := range p.recordSubsLocked() {
		_ = sc.send(exitRecord(p.id))
	}
}

// scheduleRecsLocked arms the coalesced record heartbeat: the cursor, and the
// alternate screen's picture, cost at most one record each per recWindow. The
// caller holds p.mu.
func (p *paneProc) scheduleRecsLocked() {
	if p.recTimer != nil || p.rec == nil {
		return
	}
	if len(p.recordSubsLocked()) == 0 {
		return
	}
	p.recTimer = time.AfterFunc(recWindow, p.flushRecords)
}

// flushRecords is the record heartbeat. It settles what the window coalesced and
// sends it, and it re-arms nothing: the next publish arms the next window, so a
// quiet pane stops.
func (p *paneProc) flushRecords() {
	p.mu.Lock()
	p.recTimer = nil
	if p.rec != nil && len(p.recordSubsLocked()) > 0 {
		p.rec.Tick()
		p.pushRecordsLocked()
	}
	p.mu.Unlock()
}
