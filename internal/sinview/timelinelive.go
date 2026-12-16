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
	// tried is when a render last ran, which is what the throttle reads. It
	// moves on every render and not only on a write: the render is the cost the
	// interval bounds, so an unchanged page must still wait its turn. A stamp
	// advanced only by writes stops bounding anything the moment the page goes
	// quiet, which is the case the throttle exists for.
	tried time.Time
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
	body, err := renderPage(sin.BuildStats(m.log.Transcript()).Timeline(p.session))
	if err != nil {
		return err
	}
	// The stamp moves here, before the compare, because a render is what the
	// throttle is for: a tick that renders the unchanged page again has already
	// spent what the interval exists to save.
	p.tried = m.clock()
	if !force && bytes.Equal(body, p.body) {
		return nil
	}
	if err := writePageFile(p.path, body); err != nil {
		return err
	}
	p.body = body
	return nil
}

// renderPage is the one renderer the page uses, as a variable so a test can
// count how often the throttle lets a render through. The tick's cost is the
// render, not the write, so a test that only watches the file cannot see the
// throttle fail.
var renderPage = timelineHTML

// writePageFile puts body at path in one step: a temp file in the same
// directory, then a rename over the target. A reader therefore always sees a
// whole document. Written in place, the truncate leaves a window where the page
// is empty and where a page that does load carries no meta refresh, which is the
// one thing that makes it reload at all.
//
// The temp file sits beside the target because a rename across filesystems is a
// copy, and a copy is the window this exists to close. Its mode is 0600 before
// the rename, so the page is never more readable than the log, whatever mode an
// older copy had. Every failure removes it.
func writePageFile(path string, body []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// CreateTemp already asks for 0600, and the mode is set anyway: a page
	// holding prompts and tool arguments must not depend on a helper's default
	// for how readable it is.
	if err := f.Chmod(0o600); err != nil {
		return pageTempFailed(f, tmp, err)
	}
	if _, err := f.Write(body); err != nil {
		return pageTempFailed(f, tmp, err)
	}
	if err := f.Sync(); err != nil {
		return pageTempFailed(f, tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// pageTempFailed drops a temp file that never became the page, so a failed write
// leaves no stray file beside the log.
func pageTempFailed(f *os.File, tmp string, err error) error {
	_ = f.Close()
	_ = os.Remove(tmp)
	return err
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
	if !p.tried.IsZero() && m.clock().Sub(p.tried) < pageEvery {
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
