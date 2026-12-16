package sinview

// The live browser page behind /timeline. One key inside the timetable panel
// writes the session's timetable to a stable file and opens it; while the page
// is armed the view rewrites the file on its tick, and the page's own meta
// refresh re-reads it. No server, no port, and no goroutine: every write happens
// on the loop's own goroutine, so no writer can outlive the frame.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	// follow says the page reloads itself, so it tracks a running turn. It is
	// off when the page is armed, because a reload discards every <details> the
	// operator opened and there is no way to put that state back without a
	// script. So the page opens as a snapshot that can be read, and following
	// is a key the operator presses when they want to watch a turn instead of
	// reading one.
	//
	// The refresh is inside the document, so a browser only learns about it by
	// loading the page: turning follow on writes the tag, and the operator
	// reloads once to pick it up. Turning it off needs no reload, because the
	// page they are looking at already has the tag and the next write drops it.
	follow bool
}

// pagePath is where a session's page lives: beside its log, named after the
// session, so two sessions cannot overwrite each other's page. It sits in sin's
// own session tree, which is stable, because a refresh re-reads the same path.
func pagePath(log *sin.Session) string {
	return filepath.Join(filepath.Dir(log.Path()), log.ID()+".timeline.html")
}

// togglePage is the panel's first key: the page it arms, or the follow it turns
// on and off. The states are one key because they are one thing the operator is
// holding: the page does not exist, it holds still, or it follows the turn.
//
// The second key, stopPageKey, ends the page from either live state. Stop is not
// a step in a cycle that passes through it: an operator who holds the page still
// to read a detail must not lose it by pressing the key once more.
func (m *model) togglePage() {
	switch {
	case !m.pageArmed():
		// A page left over from another log is not this session's to draw.
		m.page = nil
		m.armPage()
	case m.page.follow:
		m.stopFollowing()
	default:
		m.followTurn()
	}
	m.redrawTimeline()
}

// redrawTimeline draws the panel again so its header names what each key would
// do next. The scroll position is the operator's, so it is put back: a keypress
// here must not move the row they were reading.
func (m *model) redrawTimeline() {
	scroll := m.panelScroll
	m.showTimeline()
	m.panelScroll = min(scroll, m.maxOffset())
}

// stopFollowing writes the page one last time with no meta refresh and stops the
// tick rewriting it. The browser then holds the document still, so an opened
// <details> stays open: the reload is what closes it.
func (m *model) stopFollowing() {
	p := m.page
	if p == nil {
		return
	}
	p.follow = false
	// The last write drops the refresh element and lands the whole timetable as
	// it stood at this moment, so nothing is lost by holding it still.
	if err := m.writePage(true); err != nil {
		m.stopPage()
		m.notice, m.noticeErr = "page: "+err.Error(), true
		return
	}
	m.notice, m.noticeErr = "page held still: "+p.path, false
}

// followTurn puts the refresh element back and lets the tick follow the turn, so
// a running turn's waterfall grows in place. The browser cannot learn the tag
// from a page it has already loaded, so the operator reloads once to start
// following; every write after that is picked up on its own.
func (m *model) followTurn() {
	p := m.page
	if p == nil {
		return
	}
	p.follow = true
	if err := m.writePage(true); err != nil {
		m.stopPage()
		m.notice, m.noticeErr = "page: "+err.Error(), true
		return
	}
	m.notice, m.noticeErr = "page following: reload the tab to start: "+p.path, false
}

// pageFollowing reports whether this session's page is armed and reloading. A
// page from another log is neither, whatever the field still holds.
func (m *model) pageFollowing() bool {
	return m.pageArmed() && m.page.follow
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
	// A kill runs no defer, so the temps an interrupted write left are reaped
	// here: arming is the first moment this session is known to be live again,
	// and the only moment worth the directory read.
	reapPageTemps(path)
	if err := m.writePage(true); err != nil {
		m.stopPage()
		m.notice, m.noticeErr = "page: "+err.Error(), true
		return
	}
	if err := openPage(path); err != nil {
		m.notice, m.noticeErr = "page "+path+" (no browser: "+err.Error()+")", true
		return
	}
	// The page opens as a snapshot, so a detail can be read the moment it loads.
	// Following is the operator's next key, not the default.
	m.notice, m.noticeErr = "page "+path+" (held still; b again follows the turn)", false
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
	body, err := renderPage(sin.BuildStats(m.log.Transcript()).Timeline(p.session), p.follow)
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
//
// The second argument is whether the page reloads itself, which is the one
// thing following changes.
var renderPage = renderTimelinePage

// writePageFile puts body at path in one step: a temp file in the same
// directory, then a rename over the target. A reader therefore always sees a
// whole document. Written in place, the truncate leaves a window where the page
// is empty and where a page that does load carries no meta refresh, which is the
// one thing that makes it reload at all.
//
// The temp file sits beside the target because a rename across filesystems is a
// copy, and a copy is the window this exists to close. Its mode is 0600, so the
// page is never more readable than the log, whatever mode an older copy had.
//
// Removal is the default and the rename is the one exception. An error returns
// through the deferred remove, and so does a panic, so the only exit that keeps
// a file is the one that made the page. A kill runs no defer at all, which is
// what reapPageTemps is for.
func writePageFile(path string, body []byte) error {
	f, err := pageTemp(path)
	if err != nil {
		return err
	}
	tmp := f.Name()
	renamed := false
	defer func() {
		// The one exit that keeps the temp file is the one that renamed it into
		// the page. Everything else, error or panic, drops it here.
		if !renamed {
			_ = os.Remove(tmp)
		}
	}()
	// The mode is set on the descriptor rather than left to creation, so the
	// page is 0600 whatever the process's umask is. It holds prompts and tool
	// arguments in plaintext.
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		return err
	}
	if err := pageSync(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	renamed = true
	return nil
}

// pageSync flushes a temp file to disk before the rename. It is a variable so a
// test can prove the write drops its temp file on an exit that is not an error
// return, which is the panic the deferred remove exists for.
var pageSync = (*os.File).Sync

// pageTempAny is how much entropy a temp file's name carries. Eight bytes is
// far more than two live writers need to miss each other.
const pageTempAny = 8

// pageTemp creates the page's temp file beside it, mode 0600, and returns it.
//
// The name is built here instead of by os.CreateTemp, which reads its pattern's
// last '*' as the place for its random string: a session id holding a '*' moves
// that random part into the middle of the name, and the temp file then carries
// no name a reaper can match back to its session. Built here, the name is
// always <page>.tmp-<random>, whatever the session is called.
func pageTemp(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	prefix := pageTempPrefix(path)
	for range 100 {
		var raw [pageTempAny]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, prefix+hex.EncodeToString(raw[:]))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, nil
		}
		// A name already taken is the one failure worth another try: another
		// writer, or a kill's orphan, got there first.
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("page: no free temp name beside %s", path)
}

// pageTempPrefix is the name every temp file for this page starts with, so one
// session's files can be told apart from another's in the shared directory.
func pageTempPrefix(path string) string {
	return filepath.Base(path) + ".tmp-"
}

// pageTempAge is how old a temp file must be before anything reaps it. It guards
// the one case that is not an orphan: a second sin writing this same session
// from another pane, whose temp file is live while it writes.
//
// One write holds its temp from creation to rename, which is one write and one
// sync: about 300us for a 1.4 MB page. Ten seconds is thirty thousand times
// that, so no write that is still running can be collected, and an orphan from a
// kill is gone the next time the page is armed.
const pageTempAge = 10 * time.Second

// reapPageTemps removes the temp files a killed write left beside the page. A
// kill runs no defer, so this is the only thing that collects them: an orphan is
// a whole page, which is a second copy of every prompt and tool argument the
// session recorded, at a name the operator is never shown. The session tree has
// no other reaper, because every other door looks for .jsonl.
//
// It removes a file only when the name is this page's temp shape and nothing
// else: the page's base name, ".tmp-", then exactly 16 lower-case hex
// characters. A prefix match is not enough, and the reason is not theoretical. A
// session id is free text, so an operator can name one
// "work.timeline.html.tmp-0011223344556677", whose page is
// "work.timeline.html.tmp-0011223344556677.timeline.html". That name starts with
// session work's temp prefix, and a prefix match therefore deletes another
// session's record. Matching the whole shape cannot: the remainder after the
// prefix must be 16 hex characters, and nothing else.
//
// The age guard does not cover this and is not meant to. It protects a live
// second writer of this same page. The other session's page is simply not being
// written right now, which is what every page that is at rest looks like.
//
// A directory that cannot be read is not an error: there is nothing to reap.
func reapPageTemps(path string) {
	dir := filepath.Dir(path)
	prefix := pageTempPrefix(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !isPageTemp(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < pageTempAge {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

// isPageTemp reports whether name is exactly one of the temp files pageTemp
// makes for the page whose prefix this is: the prefix, then 16 lower-case hex
// characters, and nothing after them.
//
// The hex is checked character by character rather than with a regexp, because
// this runs over a directory listing and the rule is one line: every character
// is 0 to 9 or a to f.
func isPageTemp(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok || len(rest) != 2*pageTempAny {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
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
	// A page that is not following is the operator's: the tick must not rewrite
	// it, or the browser would reload and close the <details> they opened. It
	// also cannot rewrite it usefully: a page loaded without the refresh tag
	// never reloads, so a new body would sit unread on disk.
	if !p.follow {
		return
	}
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
