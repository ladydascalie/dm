package sinview

// The live browser page behind /timeline. One key inside the timetable panel
// writes the session's timetable to a stable file and opens it; while the page
// is armed the view rewrites the file on its tick, and the page's own meta
// refresh re-reads it. No server, no port, and no goroutine: every write happens
// on the loop's own goroutine, so no writer can outlive the frame.

import (
	"bytes"
	"os"
	"path/filepath"
	"time"

	"dm/internal/browser"
	"dm/internal/sin"
)

// pageEvery is how often a tick may rewrite the page. The page reloads itself
// once a second, so a faster write buys the operator nothing and spends disk on
// a frame nobody sees.
const pageEvery = 900 * time.Millisecond

// openPage is the browser door, as a variable so a test can prove the page was
// handed over without launching an operator's browser.
var openPage = browser.Open

// livePage is the page one session is writing.
type livePage struct {
	// session is the log the file was made from. The file belongs to that
	// session, so a switch stops this page rather than drawing another log's
	// turns into it.
	session string
	path    string
	// body is what the file holds now. A tick that renders the same bytes
	// writes nothing, so an idle session does no disk work at all.
	body []byte
	// wrote is when the file was last written, which is what the throttle reads.
	wrote time.Time
}

// pagePath is where a session's page lives: beside its log, named after the
// session, so two sessions cannot overwrite each other's page. It sits in sin's
// own session tree, which is stable, because a refresh re-reads the same path.
func pagePath(log *sin.Session) string {
	return filepath.Join(filepath.Dir(log.Path()), log.ID()+".timeline.html")
}

// togglePage is the panel's key: it opens the live page, or stops the one this
// session is writing. The panel is drawn again afterwards, because its header
// says which of the two the key would do next.
func (m *model) togglePage() {
	if m.pageArmed() {
		m.stopPage()
		m.notice, m.noticeErr = "page stopped", false
	} else {
		// A page left over from another log is not this session's to draw.
		m.page = nil
		m.armPage()
	}
	// The panel is drawn again so its header names what the key would do next.
	// The scroll position is the operator's, so it is put back: arming the page
	// must not move the row they were reading.
	scroll := m.panelScroll
	m.showTimeline()
	m.panelScroll = min(scroll, m.maxOffset())
}

// armPage writes the page, opens it in the browser, and leaves it armed for the
// tick. A browser that will not start leaves the page on disk and names its
// path, the way dm html does, so a headless box still gets the file.
func (m *model) armPage() {
	if m.log == nil {
		m.notice, m.noticeErr = "no session open", true
		return
	}
	path := pagePath(m.log)
	m.page = &livePage{session: m.log.ID(), path: path}
	if err := m.writePage(true); err != nil {
		m.stopPage()
		m.notice, m.noticeErr = "page: "+err.Error(), true
		return
	}
	if err := openPage(path); err != nil {
		m.notice, m.noticeErr = "page "+path+" (no browser: "+err.Error()+")", true
		return
	}
	m.notice, m.noticeErr = "page "+path, false
}

// stopPage ends the live page. It says nothing: the operator's own door has its
// word, and the silent doors are silent on purpose.
func (m *model) stopPage() { m.page = nil }

// pageArmed reports whether this session's page is the one being written. A
// stale page from another log is not armed, whatever the field still holds.
func (m *model) pageArmed() bool {
	p := m.page
	return p != nil && m.log != nil && p.session == m.log.ID()
}

// writePage renders the timetable to the page's file. A forced write is the
// keyboard's, which always leaves a file on disk; a tick's write happens only
// when the bytes changed.
func (m *model) writePage(force bool) error {
	p := m.page
	if p == nil || m.log == nil || p.session != m.log.ID() {
		return nil
	}
	body, err := timelineHTML(sin.BuildStats(m.log.Transcript()).Timeline(p.session))
	if err != nil {
		return err
	}
	if !force && bytes.Equal(body, p.body) {
		return nil
	}
	if err := os.WriteFile(p.path, body, 0o600); err != nil {
		return err
	}
	// The log holds prompts, tool arguments and command lines in plaintext, so
	// the page must not be more readable than the log is. A file that was
	// already there keeps its own mode through WriteFile, so the mode is set
	// rather than assumed.
	if err := os.Chmod(p.path, 0o600); err != nil {
		return err
	}
	p.body, p.wrote = body, m.clock()
	return nil
}

// refreshPage is the tick's half: throttled, and only a changed page is
// written. A page that is no longer this session's is dropped here, so a switch
// that somehow missed its own stop cannot leave the tick writing.
func (m *model) refreshPage() {
	if m.page == nil {
		return
	}
	if !m.pageArmed() {
		m.stopPage()
		return
	}
	p := m.page
	if !p.wrote.IsZero() && m.clock().Sub(p.wrote) < pageEvery {
		return
	}
	if err := m.writePage(false); err != nil {
		// A write that fails once fails every tick, so the page stops and the
		// operator reads why. A silent loop of failed writes is the one outcome
		// worse than a stale page.
		m.stopPage()
		m.notice, m.noticeErr = "page: "+err.Error(), true
	}
}
