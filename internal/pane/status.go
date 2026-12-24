package pane

import (
	"encoding/base64"
	"fmt"
	"os"
	"time"

	"dm/internal/osc"
	"dm/internal/wire"
)

// replyQuery answers the OSC 7501 feature probe with the pane's current
// status in the wire format ParseStatus accepts, written into the PTY, which
// is the terminal-to-application channel. The pane is the program's terminal,
// so the status it displays is the answer.
func (p *paneProc) replyQuery() {
	p.mu.Lock()
	st := p.st
	p.mu.Unlock()
	p.queueWrite([]byte(formatStatusQuery(st)), false)
}

// formatStatusQuery renders the answer to an OSC 7501 feature probe. The
// leading ? echoes the probe, which is the token a status-aware program
// matches to decide the terminal speaks the protocol; the pairs that follow
// are the pane's current status in the wire format ParseStatus accepts.
func formatStatusQuery(st wire.Status) string {
	s := formatStatus(st)
	return "\x1b]7501;?" + s[len("\x1b]7501;"):]
}

// formatStatus renders a status in the OSC 7501 wire format:
// state=working:app=pi:kind=gate:msg=<b64>. A stateless status reports unknown,
// the state a pane no program has named yet displays. kind= rides only when the
// status carries one, so a pane with no kind answers the probe it always did.
func formatStatus(st wire.Status) string {
	state := st.State
	if state == "" {
		state = "unknown"
	}
	s := "state=" + state
	if st.App != "" {
		s += ":app=" + st.App
	}
	if st.Kind != "" {
		s += ":kind=" + st.Kind
	}
	if st.Message != "" {
		s += ":msg=" + base64.StdEncoding.EncodeToString([]byte(st.Message))
	}
	return "\x1b]7501;" + s + "\x1b\\"
}

// cursorPos is the VT cursor, zero-based, for a cursor position report.
func (p *paneProc) cursorPos() (row, col int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.vt.Grid().Cursor()
	return c.Y, c.X
}

// cwdEvery is how often a pane samples its shell: where it stands and what
// its window title is. The cwd costs one readlink per pane per interval: a
// shell's own process carries the cwd, so a builtin cd moves it and /proc
// reports it without any shell integration.
const cwdEvery = 500 * time.Millisecond

// shellCwd is the directory a process stands in, or empty when the kernel will
// not say, as when the directory is gone.
func shellCwd(pid int) string {
	dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return ""
	}
	return dir
}

// watchShell samples the shell every cwdEvery: where it stands and what its
// window title is. The poll is the coalescer, so a burst of cds costs one cwd
// report and an animated title costs one title report per sample.
func (p *paneProc) watchShell() {
	_, cmd := p.shellProc()
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	for {
		time.Sleep(cwdEvery)
		p.sampleCwd(pid)
		p.sampleTitle()
	}
}

// sampleCwd reports the shell's directory when it moved.
func (p *paneProc) sampleCwd(pid int) {
	dir := shellCwd(pid)
	if dir == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if dir != p.cwd {
		p.cwd = dir
		p.broadcastLocked(wire.Msg{Type: "cwd", Cwd: dir})
	}
}

// sampleTitle reports the shell's OSC window title when it moved. A program
// that never sets one reports nothing, so the pane keeps an empty title.
//
// The title is a program-controlled string the snapshot, the desk rail and
// every reader draw, so it is scrubbed with the pane's value list here, at the
// one point every later reader passes through, the way setStatus scrubs the
// message and the app. The scrub and the store are one step under the pane's
// lock, the same order setStatus holds: a set that landed between them would
// install a new list and the report would store the raw text with no later set
// to revisit it.
func (p *paneProc) sampleTitle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.titleRaw = p.vt.Title()
	p.storeTitleLocked(p.scrub.redactText(p.titleRaw))
}

// storeTitleLocked records a title and publishes it when it changed. The
// caller holds p.mu and passes a title already scrubbed with the current list.
func (p *paneProc) storeTitleLocked(title string) {
	if title == p.title {
		return
	}
	p.title = title
	p.broadcastLocked(wire.Msg{Type: "title", Res: jsonRaw(map[string]any{"title": title})})
}

// setStatus records and publishes a status report. The OSC filter decodes the
// report out of the byte stream, so the stream stage never sees it: the
// message and the app name are scrubbed here, at the one point every later
// reader passes through (the status broadcast, the read and status actions,
// the box post, the desktop notification and the state file). Scrubbing the
// sequence's text would not do: the message arrives base64 in the wire format
// and JSON before it, so the decoded string is the only place the value can be
// caught. The state itself is always recorded, so a report that carried a
// value still settles a wait.
func (p *paneProc) setStatus(st wire.Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// The scrub and the store are one step under the pane's lock. A set that
	// landed between them would install a new list and rescrub the status
	// stored before it, and this report, scrubbed on the old list, would then
	// store the raw text with no later set to revisit it.
	p.storeStatusLocked(p.scrubbedStatusLocked(st))
}

// setSession records and publishes the session a program named on OSC 7502.
// The frame is metadata, not output: the filter consumes it, so nothing here
// is scrubbed or reaches the stream. The pane keeps the last value so a reader
// that attaches after the report still sees it through the replay reply. A
// clear arrives as the zero Session: the pair goes and an empty frame tells
// every reader, so a pane that fell back to a shell stops showing a
// transcript.
func (p *paneProc) setSession(s osc.Session) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.storeSessionLocked(s)
}

// storeSessionLocked records a session and publishes it when it changed. A
// clear stores the zero pair and publishes an empty frame; a clear on a pane
// that already holds none changes nothing and wakes nobody. The caller holds
// p.mu.
func (p *paneProc) storeSessionLocked(s osc.Session) {
	if p.sessionFile == s.File && p.sessionID == s.ID {
		return
	}
	p.sessionFile, p.sessionID = s.File, s.ID
	p.broadcastLocked(wire.Msg{Type: "session", Res: jsonRaw(map[string]any{
		"sessionFile": s.File, "sessionID": s.ID,
	})})
}

// setSecrets installs a value list and re-applies it to the stored status and
// title. It is the one writer's other half: a status or title stored before
// the set was scrubbed with an empty list, and that text is what the reads
// draw from, so the new list has to reach them too. The list, the rescrub and
// the store are one step under the pane's lock, so a report cannot scrub on the
// old list and store after the rescrub has looked. The status and the title are
// republished only when the text changed, so a push that exposes nothing is not
// a wake-up for every client.
//
// The lock order is the pane's then the scrubber's. Nothing takes them the
// other way: the filter and the read loop scrub before they take p.mu.
func (p *paneProc) setSecrets(values []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scrub.set(values)
	p.storeStatusLocked(p.scrubbedStatusLocked(p.st))
	p.storeTitleLocked(p.scrub.redactText(p.titleRaw))
}

// scrubbedStatusLocked scrubs a status's message and app with the current
// value list. The caller holds p.mu, which is what keeps the list from moving
// between the scrub and the store.
func (p *paneProc) scrubbedStatusLocked(st wire.Status) wire.Status {
	st.Message = p.scrub.redactText(st.Message)
	st.App = p.scrub.redactText(st.App)
	return st
}

// storeStatusLocked records a status and publishes it when it changed. The
// caller holds p.mu.
func (p *paneProc) storeStatusLocked(st wire.Status) {
	if p.st == st {
		return
	}
	p.st = st
	p.broadcastLocked(wire.Msg{Type: "status", St: &st})
}

func (p *paneProc) shutdown() {
	p.signalShellReady()
	ptmx, cmd := p.shellProc()
	if ptmx != nil {
		_ = ptmx.Close()
	}
	hangupShell(cmd)
}
