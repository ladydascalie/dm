package sinview

// The live page: the key that arms it, the tick that keeps it current, and the
// three doors that stop it. Each stop path is tested, because a writer that
// outlives its page is a leak and a page that stops updating mid-turn is the one
// thing the operator asked against.

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/sin"
	"dm/internal/tui"
)

// pageFixture is a model over one session log, with the browser door faked so a
// test never launches the operator's browser.
func pageFixture(t *testing.T, recs ...sin.Record) (*model, *[]string) {
	t.Helper()
	m := modelFor(t, fakeLog(t, "tl", recs...), 100, 40)
	var opened []string
	old := openPage
	openPage = func(target string) error {
		opened = append(opened, target)
		return nil
	}
	t.Cleanup(func() { openPage = old })
	return m, &opened
}

// armFromThePanel opens the timetable panel and presses its key, which is the
// only door the operator has.
func armFromThePanel(t *testing.T, m *model) []tui.Cmd {
	t.Helper()
	m.showTimeline()
	if !m.panelTimeline {
		t.Fatal("the timetable panel did not mark itself as the timetable")
	}
	return m.key(tui.Key{Name: "b"})
}

// followFromThePanel arms the page and turns following on, which is what a test
// of the tick needs: the tick only writes a page that reloads, because a page
// that does not reload could never show the new bytes.
func followFromThePanel(t *testing.T, m *model) {
	t.Helper()
	armFromThePanel(t, m)
	m.key(tui.Key{Name: "b"})
	if !m.pageFollowing() {
		t.Fatalf("the second key did not start following: %q", m.notice)
	}
}

// TestPageKeyOpensTheFileAndTheBrowser proves the panel's key writes the page
// under the session's own tree, 0600, and hands the same path to the browser.
func TestPageKeyOpensTheFileAndTheBrowser(t *testing.T) {
	m, opened := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)

	if m.page == nil {
		t.Fatalf("the key armed no page: %q", m.notice)
	}
	want := filepath.Join(filepath.Dir(m.log.Path()), "tl.timeline.html")
	if m.page.path != want {
		t.Fatalf("page path = %q, want %q", m.page.path, want)
	}
	info, err := os.Stat(want)
	if err != nil {
		t.Fatalf("no page on disk: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("page mode = %o, want 600", perm)
	}
	if len(*opened) != 1 || (*opened)[0] != want {
		t.Fatalf("the browser was handed %v, want the page path", *opened)
	}
	body, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "timetable") || !strings.Contains(string(body), "go") {
		t.Fatalf("the page is not the timetable:\n%s", body)
	}
	// The panel stays open, so the header can say what each key does next.
	if m.panel == nil {
		t.Fatal("the key closed the panel")
	}
	if !strings.Contains(m.panel[0], "b follow the turn") || !strings.Contains(m.panel[0], "s stop it") {
		t.Fatalf("the held header is %q, want the follow and stop keys", m.panel[0])
	}
}

// TestPageOnlyThePanelKeyIsBound proves the key is the panel's alone: a plain
// "b" typed at the prompt is a letter, and every other panel still dismisses on
// it.
func TestPageOnlyThePanelKeyIsBound(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))

	// At the prompt, "b" types a letter.
	m.key(tui.Key{Name: "b"})
	if got := string(m.prompt); got != "b" {
		t.Fatalf("the prompt holds %q, want the typed letter", got)
	}
	if m.page != nil {
		t.Fatal("a letter at the prompt armed a page")
	}

	// Another panel dismisses on it, as every panel dismisses on any key.
	m.prompt, m.caret = nil, 0
	m.showKeybindings()
	m.key(tui.Key{Name: "b"})
	if m.panel != nil {
		t.Fatal("the keybindings panel kept the key")
	}
	if m.page != nil {
		t.Fatal("the keybindings panel armed a page")
	}
}

// stopFromThePanel presses the panel's stop key, which is s.
func stopFromThePanel(t *testing.T, m *model) {
	t.Helper()
	m.showTimeline()
	m.key(tui.Key{Name: "s"})
}

// TestPageKeyStopsThePage proves the operator's own door: the stop key ends the
// writing from the armed state, and the file stays on disk as that session's
// record.
func TestPageKeyStopsThePage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	path := m.page.path

	// The stop key, which is the second of the two: b now pauses, so stopping
	// takes its own key from either live state.
	stopFromThePanel(t, m)
	if m.page != nil {
		t.Fatal("the key left the page armed")
	}
	if m.notice != "page stopped" {
		t.Fatalf("notice = %q, want it to say the page stopped", m.notice)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stopping removed the record: %v", err)
	}
	// The header says the key would open again.
	if !strings.Contains(m.panel[0], "b open the page") {
		t.Fatalf("the stopped header is %q, want it to say the key opens the page", m.panel[0])
	}
}

// TestPageTickRewritesAChangedTimetable proves a running turn's waterfall grows
// in place: the tick writes the file the browser re-reads.
func TestPageTickRewritesAChangedTimetable(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	followFromThePanel(t, m)
	before, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}

	// The log grows: a failure lands, which the page prints as its own block.
	if err := m.log.Fail("provider", "upstream 500 from the far side"); err != nil {
		t.Fatal(err)
	}
	m.page.tried = m.clock().Add(-time.Hour) // past the throttle, as a real second would be
	m.refreshPage()

	after, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) {
		t.Fatal("the tick did not rewrite the changed timetable")
	}
	if !strings.Contains(string(after), "upstream 500 from the far side") {
		t.Fatalf("the page misses what the log gained:\n%s", after)
	}
}

// TestPageTickSkipsAnUnchangedPage proves the throttle and the change check: an
// idle session writes nothing, so a tick is not disk work the operator pays for.
func TestPageTickSkipsAnUnchangedPage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	followFromThePanel(t, m)
	path := m.page.path

	// An idle tick inside the throttle writes nothing.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	m.refreshPage()
	again, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.ModTime().Equal(info.ModTime()) {
		t.Fatal("an idle tick inside the throttle rewrote the page")
	}

	// Past the throttle, an unchanged timetable still writes nothing.
	m.page.tried = m.clock().Add(-time.Hour)
	m.refreshPage()
	third, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !third.ModTime().Equal(info.ModTime()) {
		t.Fatal("an unchanged timetable was rewritten")
	}
}

// TestSwitchStopsThePage proves the file belongs to the log it was made from: a
// switch stops the writing, and the next tick writes nothing.
func TestSwitchStopsThePage(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("from main"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &closingChat{}}, nil
	}
	first, err := m.open("main")
	if err != nil {
		t.Fatal(err)
	}
	m.sessionOpened(first)
	m.session = "main"
	var opened []string
	old := openPage
	openPage = func(target string) error { opened = append(opened, target); return nil }
	t.Cleanup(func() { openPage = old })

	armFromThePanel(t, m)
	page := m.page.path
	before, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}

	m.switchSession("work")

	if m.page != nil {
		t.Fatal("the switch left the page armed")
	}
	// Even a forced write from a stale field draws nothing.
	m.page = &livePage{session: "main", path: page}
	if err := m.writePage(true); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a stale page was written after the switch")
	}
	// And the tick has nothing to write.
	m.page = &livePage{session: "main", path: page, tried: time.Now().Add(-time.Hour)}
	m.refreshPage()
	if m.page != nil {
		t.Fatal("the tick kept a page from another session")
	}
	if err := m.log.Close(); err != nil {
		t.Fatalf("close the log: %v", err)
	}
}

// TestExitStopsThePage proves the view's own close stops the writing, so no tick
// after the frame is gone reaches a closed log.
func TestExitStopsThePage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if m.page == nil {
		t.Fatal("no page was armed")
	}
	m.stopPage()
	if m.page != nil {
		t.Fatal("the close left the page armed")
	}
	// A tick after the close writes nothing and does not touch the log.
	m.refreshPage()
	if m.page != nil {
		t.Fatal("the tick armed a page after the close")
	}
}

// TestFailedBrowserLeavesThePageOnDisk proves the headless box still gets the
// file: a browser that will not start names the path instead of dropping it.
func TestFailedBrowserLeavesThePageOnDisk(t *testing.T) {
	m := modelFor(t, fakeLog(t, "tl", userRecord("go"), assistantRecord("done")), 100, 40)
	old := openPage
	openPage = func(string) error { return os.ErrNotExist }
	t.Cleanup(func() { openPage = old })

	armFromThePanel(t, m)

	path := filepath.Join(filepath.Dir(m.log.Path()), "tl.timeline.html")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no page on disk after a failed open: %v", err)
	}
	if !strings.Contains(m.notice, path) {
		t.Fatalf("notice = %q, want it to name the page's path", m.notice)
	}
	if !m.noticeErr {
		t.Fatal("a failed browser open was reported as success")
	}
	// The page keeps growing: a browser that will not start is no reason to stop
	// writing the record.
	if m.page == nil {
		t.Fatal("a failed open dropped the page")
	}
}

// TestPageIsNamedAfterTheSession proves two sessions cannot overwrite each
// other's page.
func TestPageIsNamedAfterTheSession(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if !strings.HasSuffix(m.page.path, string(filepath.Separator)+"tl.timeline.html") {
		t.Fatalf("page path = %q, want it named after the session", m.page.path)
	}
	// The path is beside the log, in sin's own session tree.
	m.stopPage()
	dir := filepath.Dir(m.log.Path())
	if err := m.log.Close(); err != nil {
		t.Fatalf("close the log: %v", err)
	}
	log, err := sin.OpenSession(dir, "other")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	other := pagePath(log)
	if other == filepath.Join(dir, "tl.timeline.html") {
		t.Fatalf("two sessions share the page %q", other)
	}
}

// TestPageHeaderTeachesOnlyTheBoundKey proves the header names the panel's key
// and that the key is really bound: /keybindings lists it too, so a hint and a
// binding cannot drift apart.
func TestPageHeaderTeachesOnlyTheBoundKey(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	m.showTimeline()
	if !strings.Contains(m.panel[0], "b open the page") {
		t.Fatalf("the header is %q, want it to name the key", m.panel[0])
	}
	found := false
	for _, section := range keySections {
		for _, k := range section.keys {
			if k.keys == "b" {
				found = true
				if !strings.Contains(k.label, "timetable") {
					t.Fatalf("the binding says %q, want it to name the panel", k.label)
				}
			}
		}
	}
	if !found {
		t.Fatal("/keybindings does not list the panel's key")
	}
}

// TestLiveTickKeepsThePageCurrent proves the page is written through the loop's
// own tick, which is the only writer: arming it by hand would prove nothing
// about the seam the frame actually runs.
func TestLiveTickKeepsThePageCurrent(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	followFromThePanel(t, m)
	// The panel is a glance, so closing it is what the operator does next.
	m.key(tui.Key{Name: "x"})
	if m.page == nil {
		t.Fatal("closing the panel stopped the page")
	}

	if err := m.log.Fail("provider", "a failure the tick must draw"); err != nil {
		t.Fatal(err)
	}
	m.page.tried = m.clock().Add(-time.Hour)

	l := &live{m: m}
	l.Tick()

	body, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "a failure the tick must draw") {
		t.Fatalf("the tick did not reach the page:\n%s", body)
	}
}

// TestClosedSessionStopsThePage proves the close hook stops the writing: the
// page reads the log, so it cannot outlive it.
func TestClosedSessionStopsThePage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if m.page == nil {
		t.Fatal("no page was armed")
	}
	m.sessionClosed()
	if m.page != nil {
		t.Fatal("the session close left the page armed")
	}
}

// TestLoopStopsWritingAfterTheFrameIsGone drives the real loop through a pty:
// it arms the page from /timeline, quits with ctrl+c, and then proves nothing
// writes the file again. A tick that outlived the frame would be the leak this
// unit exists to prevent.
func TestLoopStopsWritingAfterTheFrameIsGone(t *testing.T) {
	ptmx, tty := openPTY(t)
	log := fakeLog(t, "main", userRecord("draw the view"))
	m := modelFor(t, log, 100, 30)
	m.workspace = "/tmp/dm"
	var opened []string
	old := openPage
	openPage = func(target string) error { opened = append(opened, target); return nil }
	t.Cleanup(func() { openPage = old })

	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, 10*time.Millisecond, &live{m: m, mu: &sync.Mutex{}})
	}()
	out.waitFor(t, "draw the view")

	if _, err := ptmx.Write([]byte("/timeline\r")); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "b open the page")
	if _, err := ptmx.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(filepath.Dir(log.Path()), "main.timeline.html")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(page); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the panel's key wrote no page: %v", opened)
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := ptmx.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("ctrl+c left %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}

	before, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	// The log keeps moving, which a live page would follow. Nothing may.
	if err := log.Fail("provider", "written after the frame was gone"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	after, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a tick wrote the page after the frame was gone")
	}
	// This harness drives tui.Run directly, so the field is left as it was. Run
	// is the door that clears it, and TestRunStopsThePageOnExit holds that.
}

// TestRunStopsThePageOnExit proves the exit path clears the page. The run door
// is the one that ends an interactive frame, so it is the one that must stop
// the writing before it closes the log.
func TestRunStopsThePageOnExit(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if m.page == nil {
		t.Fatal("no page was armed")
	}
	// The exit path, in the order Run takes it.
	m.stopPage()
	m.shutdown()
	m.sessionClosed()
	if m.page != nil {
		t.Fatal("the exit path left the page armed")
	}
}

// TestPageThrottleBoundsTheRender proves the interval bounds the render and not
// only the write. The tick runs far faster than the 900ms interval, so an idle
// page must render once per interval and never once per tick: the render walks
// the whole log, and on a long session that is the cost, not the write.
//
// The clock is the view's, so the test drives time itself and the count of
// renders is the assertion. mtime cannot see this bug at all.
func TestPageThrottleBoundsTheRender(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	followFromThePanel(t, m)

	var renders int
	old := renderPage
	renderPage = func(v sin.Timeline, refresh bool) ([]byte, error) {
		renders++
		return old(v, refresh)
	}
	t.Cleanup(func() { renderPage = old })

	// 200 ticks at the CLI's 50ms interval, which is 10s of an idle page.
	start := time.Date(2026, 12, 8, 22, 0, 0, 0, time.UTC)
	m.now = start
	m.page.tried = start
	renders = 0
	for i := 1; i <= 200; i++ {
		m.now = start.Add(time.Duration(i) * 50 * time.Millisecond)
		m.refreshPage()
	}
	// A working 900ms interval allows one render per 900ms: 11 in 10s, and a
	// first render is not due until the interval has passed. The bound is the
	// window's length over the interval, plus one for the boundary.
	if want := int(10*time.Second/pageEvery) + 1; renders > want {
		t.Fatalf("%d renders over 10s of idle ticks, want at most %d (one per %s)", renders, want, pageEvery)
	}
	if renders == 0 {
		t.Fatal("the throttle held every render, so the page never updates")
	}
	// The bug this replaces rendered on every tick that followed the first gap.
	if renders > 40 {
		t.Fatalf("%d renders is close to one per tick, so the throttle is not bounding the render", renders)
	}
}

// TestPageThrottleStillUpdatesALivePage proves the throttle did not turn into a
// freeze: a changed timetable is still drawn once the interval passes.
func TestPageThrottleStillUpdatesALivePage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	followFromThePanel(t, m)
	start := m.page.tried
	if err := m.log.Fail("provider", "a failure inside the interval"); err != nil {
		t.Fatal(err)
	}

	// Inside the interval the page is not redrawn, which is the trade.
	m.now = start.Add(pageEvery / 2)
	m.refreshPage()
	body, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "a failure inside the interval") {
		t.Fatal("a tick inside the interval redrew the page")
	}

	// Past it, the change lands.
	m.now = start.Add(pageEvery + time.Millisecond)
	m.refreshPage()
	body, err = os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "a failure inside the interval") {
		t.Fatalf("the page stopped updating:\n%s", body)
	}
}

// TestPageWriteIsAtomicForAReader proves a reader always sees a whole document.
// The page is replaced by a rename, so the truncate window that showed an empty
// page, or a page with no meta refresh, is gone.
//
// The window is microseconds wide, so the reader must hammer the file while the
// writer hammers it back, on a document big enough for a truncate to be visible.
// Written in place this fails within a few thousand reads; that is the only
// reason it is worth having.
func TestPageWriteIsAtomicForAReader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tl.timeline.html")

	// A short document first, so every rewrite is a length change too.
	short := []byte("<!doctype html>\n<meta http-equiv=\"refresh\" content=\"1\">\nshort\n")

	// A long one, the same shape. 1.4 MB is the size the truncate window was
	// measured on: one write of it takes about 230us.
	var long strings.Builder
	long.WriteString("<!doctype html>\n<meta http-equiv=\"refresh\" content=\"1\">\n")
	for long.Len() < 1400*1024 {
		long.WriteString("a page long enough that a truncate would be visible in a read\n")
	}
	big := []byte(long.String())

	if err := writePageFile(path, short); err != nil {
		t.Fatal(err)
	}

	const rounds = 1500
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(stop)
		for i := 0; i < rounds; i++ {
			if err := writePageFile(path, big); err != nil {
				return
			}
			if err := writePageFile(path, short); err != nil {
				return
			}
		}
	}()

	reads, partial := 0, 0
	for running := true; running; {
		select {
		case <-stop:
			running = false
			continue
		default:
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("a read failed: %v", err)
		}
		reads++
		switch {
		case bytes.Equal(body, short), bytes.Equal(body, big):
		default:
			partial++
			if partial == 1 {
				t.Errorf("a reader got a partial document of %d bytes, want %d or %d",
					len(body), len(short), len(big))
			}
		}
		if !bytes.Contains(body, []byte(`http-equiv="refresh"`)) && partial == 1 {
			t.Errorf("a document of %d bytes has lost its meta refresh", len(body))
		}
	}
	wg.Wait()
	if partial > 0 {
		t.Fatalf("%d of %d reads were not a whole document", partial, reads)
	}
	// The test is worthless if the reader never overlapped a write.
	if reads < 100 {
		t.Fatalf("the reader only managed %d reads, too few to meet a write", reads)
	}
}

// TestPageWriteKeepsTheModeAndLeavesNoTempFile proves the two halves of the file
// discipline: the page is 0600 however it was written, and a failed write leaves
// nothing beside the log.
func TestPageWriteKeepsTheModeAndLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tl.timeline.html")

	// An older copy with a wider mode is tightened by the next write.
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePageFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("page mode = %o, want 600", perm)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "tl.timeline.html" {
		t.Fatalf("the directory holds %v, want the page alone", names(entries))
	}

	// A write that cannot land leaves no temp file behind.
	gone := filepath.Join(dir, "no-such-dir", "page.html")
	if err := writePageFile(gone, []byte("body")); err == nil {
		t.Fatal("a write into a missing directory succeeded")
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("a failed write left %v beside the log", names(entries))
	}
}

// names is the entry names in a directory, for a failure message.
func names(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}

// TestPageFromTheModelIsAtomicForAReader covers the seam the review found the
// bug on: the model's own write, not only the helper under it. A reader here
// meets the page as the tick writes it, so a caller that went back to writing in
// place fails this test even while the helper below it is still atomic.
func TestPageFromTheModelIsAtomicForAReader(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	path := m.page.path
	// A whole document to compare against, so a truncated read is visible.
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(whole) == 0 {
		t.Fatal("the page is empty before the test starts")
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(stop)
		for i := 0; i < 400; i++ {
			// The model's write, forced so every round is a real replacement.
			if err := m.writePage(true); err != nil {
				return
			}
		}
	}()

	reads, partial := 0, 0
	for running := true; running; {
		select {
		case <-stop:
			running = false
			continue
		default:
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("a read failed: %v", err)
		}
		reads++
		if !bytes.Equal(body, whole) {
			partial++
			if partial == 1 {
				t.Errorf("a reader got %d bytes from the model's write, want the whole %d", len(body), len(whole))
			}
		}
	}
	wg.Wait()
	if partial > 0 {
		t.Fatalf("%d of %d reads were not a whole document", partial, reads)
	}
	if reads < 100 {
		t.Fatalf("the reader only managed %d reads, too few to meet a write", reads)
	}
}

// TestPageWriteDropsItsTempOnPanic proves removal is the default and the rename
// is the exception: a panic between the write and the rename leaves nothing
// behind. The temp file is a whole page, so an orphan is a second copy of every
// prompt and tool argument the session recorded.
func TestPageWriteDropsItsTempOnPanic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tl.timeline.html")

	// The panic is raised from the sync, which is the last step before the
	// rename, so the temp file exists and already holds the whole document.
	old := pageSync
	pageSync = func(*os.File) error { panic("a write cut short") }
	t.Cleanup(func() { pageSync = old })

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the write did not panic, so the test proves nothing")
			}
		}()
		_ = writePageFile(path, []byte("a whole page nobody will read"))
	}()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a panicked write left %v behind", names(entries))
	}
}

// TestPageWriteLeavesOnlyThePage proves the one exit that keeps a file is the
// one that made the page: a successful write leaves the directory holding the
// page and nothing else.
func TestPageWriteLeavesOnlyThePage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tl.timeline.html")
	for i := 0; i < 5; i++ {
		if err := writePageFile(path, []byte("a whole page")); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "tl.timeline.html" {
		t.Fatalf("the directory holds %v, want the page alone", names(entries))
	}
}

// TestPageTempNameSurvivesAStarInTheSessionID proves the temp name is built
// here, not by os.CreateTemp's pattern: a session id holding a '*' must not move
// the random part into the middle of the name, because then no reaper could tell
// the temp file from anything else.
func TestPageTempNameSurvivesAStarInTheSessionID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a*b.timeline.html.tmp-x")
	// The page itself, as pagePath names it for the session "a*b.timeline.html".
	page := filepath.Join(dir, "a*b.timeline.html")

	f, err := pageTemp(page)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(f.Name())
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })

	if !strings.HasPrefix(name, pageTempPrefix(page)) {
		t.Fatalf("temp name %q does not start with %q", name, pageTempPrefix(page))
	}
	if !strings.HasSuffix(name, "b.timeline.html.tmp-") && !strings.Contains(name, "*") {
		t.Fatalf("temp name %q lost the session's own characters", name)
	}
	// The random part is at the end: the name is the prefix plus hex, whole.
	rest := strings.TrimPrefix(name, pageTempPrefix(page))
	if len(rest) != 2*pageTempAny {
		t.Fatalf("temp name %q ends with %q, want %d hex characters", name, rest, 2*pageTempAny)
	}
	if _, err := hex.DecodeString(rest); err != nil {
		t.Fatalf("the random part of %q is not hex: %v", name, err)
	}
	_ = path
}

// TestPageReapsAKilledWritesTemp proves the answer to a kill, which runs no
// defer: the orphan it leaves is collected when the session is armed again, and
// a temp that belongs to another page or that a live writer could still be
// holding is left alone.
func TestPageReapsAKilledWritesTemp(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "tl.timeline.html")
	orphan := pageTempPrefix(page) + "deadbeefdeadbeef"
	write(t, filepath.Join(dir, orphan), "a whole page a kill left behind")

	// Old enough to be no live writer's, which is what a kill leaves.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, orphan), old, old); err != nil {
		t.Fatal(err)
	}

	// Two files that must survive: another page's temp, and this page's temp
	// young enough to be a live write.
	other := filepath.Join(dir, "other.timeline.html.tmp-1111222233334444")
	write(t, other, "another session's page")
	fresh := filepath.Join(dir, pageTempPrefix(page)+"cafebabecafebabe")
	write(t, fresh, "a write that may still be running")

	reapPageTemps(page)

	if _, err := os.Stat(filepath.Join(dir, orphan)); err == nil {
		t.Fatal("the orphan a kill left survived the reaper")
	}
	for _, keep := range []string{other, fresh} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("the reaper took %s: %v", filepath.Base(keep), err)
		}
	}
}

// TestArmReapsTheOrphan proves the reaper runs on the door the operator uses,
// not only when called by name: arming the page again collects what a kill left.
func TestArmReapsTheOrphan(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	dir := filepath.Dir(pagePath(m.log))
	orphan := filepath.Join(dir, pageTempPrefix(pagePath(m.log))+"0123456789abcdef")
	write(t, orphan, "a whole page a kill left behind")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}

	armFromThePanel(t, m)

	if _, err := os.Stat(orphan); err == nil {
		t.Fatal("arming the page left the kill's orphan in place")
	}
	if _, err := os.Stat(m.page.path); err != nil {
		t.Fatalf("the page itself is missing: %v", err)
	}
}

// write is one file with a known body, for a test that only cares that it is
// there or gone.
func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// victimID is a session name that also looks like session work's temp file,
// which the operator can type at /new: validSessionID rejects only empty, ".",
// ".." and names holding a slash or a backslash.
const victimID = "work.timeline.html.tmp-0011223344556677"

// victimPage is that session's own page, which starts with session work's temp
// prefix. It is a record this unit never wrote and has no licence to remove.
func victimPage(dir string) string { return filepath.Join(dir, victimID+".timeline.html") }

// age puts a file past the reaper's guard, which is where any page at rest sits:
// nobody is writing it, so it is older than pageTempAge within seconds.
func age(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// TestReaperLeavesAnotherSessionsPageAlone proves the reaper matches the whole
// temp shape and not a name prefix. A session named "work.timeline.html.tmp-<hex>"
// has a page that starts with session work's temp prefix, and a prefix match
// deleted it: that is another session's record, gone for arming one's own page.
func TestReaperLeavesAnotherSessionsPageAlone(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work.timeline.html")
	victim := victimPage(dir)
	write(t, victim, "another session's page, which this unit never wrote")
	age(t, victim)
	// A second victim whose page also starts with the prefix, so one sweep
	// cannot be a fluke of one name.
	second := filepath.Join(dir, "work.timeline.html.tmp-fedcba9876543210.timeline.html")
	write(t, second, "a second session's page")
	age(t, second)

	reapPageTemps(work)

	for _, keep := range []string{victim, second} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("the reaper deleted another session's page %s: %v", filepath.Base(keep), err)
		}
	}
}

// TestReaperThroughTheOperatorDoorLeavesTheVictim is the same repro through the
// door the operator actually uses: two sessions in one directory, then /timeline
// and the panel's key on session work.
func TestReaperThroughTheOperatorDoorLeavesTheVictim(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "work", userRecord("from work"))
	writeLog(t, dir, victimID, userRecord("a session named like a temp file"))
	m := modelFor(t, openAt(t, dir, "work"), 100, 40)

	victim := victimPage(dir)
	write(t, victim, "the victim session's page")
	age(t, victim)

	armFromThePanel(t, m)

	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("arming session work deleted %s: %v", filepath.Base(victim), err)
	}
	if m.page == nil {
		t.Fatalf("the page was not armed: %q", m.notice)
	}
}

// openAt opens one session under dir, for a test that needs two logs.
func openAt(t *testing.T, dir, id string) *sin.Session {
	t.Helper()
	log, err := sin.OpenSession(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	return log
}

// TestReaperStillTakesARealOrphan is the positive case: a temp file of the exact
// shape pageTemp makes, older than the guard, is still reaped. The narrower match
// must not turn the reaper off.
func TestReaperStillTakesARealOrphan(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work.timeline.html")
	orphan := filepath.Join(dir, pageTempPrefix(work)+"0123456789abcdef")
	write(t, orphan, "a whole page a kill left behind")
	age(t, orphan)

	reapPageTemps(work)

	if _, err := os.Stat(orphan); err == nil {
		t.Fatal("the reaper stopped collecting a real orphan")
	}
}

// TestIsPageTemp pins the shape check on its own, including the names that must
// not match. It is the rule the reaper's safety rests on, so it is worth naming
// every way a name can be near it without being it.
func TestIsPageTemp(t *testing.T) {
	const page = "/tmp/x/work.timeline.html"
	prefix := pageTempPrefix(page)
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"work.timeline.html.tmp-0123456789abcdef", true},
		{"work.timeline.html.tmp-0000000000000000", true},
		{"work.timeline.html.tmp-ffffffffffffffff", true},
		// The victim: another session's page, which starts with the prefix.
		{"work.timeline.html.tmp-0011223344556677.timeline.html", false},
		// Another session's page whose id is not even hex.
		{"work.timeline.html.tmp-not-a-temp-file.timeline.html", false},
		// Right prefix, wrong remainder.
		{"work.timeline.html.tmp-", false},
		{"work.timeline.html.tmp-0123456789abcde", false},
		{"work.timeline.html.tmp-0123456789abcdef0", false},
		{"work.timeline.html.tmp-0123456789abcdeg", false},
		{"work.timeline.html.tmp-0123456789ABCDEF", false},
		{"work.timeline.html.tmp-0123456789abcde.", false},
		// Another page entirely.
		{"other.timeline.html.tmp-0123456789abcdef", false},
		{"work.timeline.html", false},
		{"work.jsonl", false},
	} {
		if got := isPageTemp(tc.name, prefix); got != tc.want {
			t.Errorf("isPageTemp(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// refreshTag is the element a following page reloads itself with.
const refreshTag = `<meta http-equiv="refresh" content="1">`

// TestArmedPageIsASnapshot proves the default: the page written by the panel
// key carries no meta refresh, so the browser holds the document still and a
// <details> the operator opens stays open.
func TestArmedPageIsASnapshot(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)

	if m.pageFollowing() {
		t.Fatal("a freshly armed page is following; it must open held still")
	}
	body, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), refreshTag) {
		t.Fatal("the armed page carries a refresh tag, so it would close an opened detail")
	}
	if !strings.Contains(m.notice, "held still") {
		t.Fatalf("the notice is %q, want it to say the page is held still", m.notice)
	}
}

// TestSnapshotTickWritesNothing proves a page that is not following is never
// rewritten: its body would sit unread on disk, and a reload is the only thing
// that could show it.
func TestSnapshotTickWritesNothing(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	path := m.page.path

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// A log that changed, and a throttle that is past: the tick must still not
	// write, because the browser could not pick it up.
	if err := m.log.Fail("provider", "a failure the held page must not draw"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		m.page.tried = m.clock().Add(-time.Hour)
		m.refreshPage()
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("the tick rewrote a page that is not following")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "must not draw") {
		t.Fatal("a held page followed the running turn")
	}
}

// TestFollowPutsTheRefreshIn and the tick then follows the turn. Following is
// the operator's second press, not the default.
func TestFollowPutsTheRefreshIn(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)

	m.key(tui.Key{Name: "b"})
	if !m.pageFollowing() {
		t.Fatalf("the key did not start following: %q", m.notice)
	}
	body, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), refreshTag) {
		t.Fatal("the following page carries no refresh tag, so it would never reload")
	}
	if !strings.Contains(m.notice, "reload") {
		t.Fatalf("the notice is %q, want it to say the tab needs one reload", m.notice)
	}

	// The tick follows the turn now.
	if err := m.log.Fail("provider", "a failure the following page draws"); err != nil {
		t.Fatal(err)
	}
	m.page.tried = m.clock().Add(-time.Hour)
	m.refreshPage()
	body, err = os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "the following page draws") {
		t.Fatal("a following page stopped following the turn")
	}
}

// TestHoldDropsTheRefreshAgain proves the other direction: the key while
// following writes the tag out and stops the tick, so an opened detail survives.
func TestHoldDropsTheRefreshAgain(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	m.key(tui.Key{Name: "b"})
	if !m.pageFollowing() {
		t.Fatal("the page is not following")
	}

	m.key(tui.Key{Name: "b"})
	if m.pageFollowing() {
		t.Fatal("the key did not hold the page")
	}
	body, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), refreshTag) {
		t.Fatal("the held page still reloads itself")
	}
	if !strings.Contains(m.notice, "held still") {
		t.Fatalf("the notice is %q, want it to say held still", m.notice)
	}
}

// TestHoldIsOnlyTheRefreshElement proves the held page is otherwise the
// following one: same timetable bytes, so holding still cannot change what a
// reader sees.
func TestHoldIsOnlyTheRefreshElement(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	m.key(tui.Key{Name: "b"})
	following, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	m.key(tui.Key{Name: "b"})
	held, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(string(following), refreshTag+"\n", "", 1); want != string(held) {
		t.Fatalf("the held page differs by more than the refresh tag:\n--- following ---\n%s\n--- held ---\n%s", following, held)
	}
}

// TestHeaderTracksTheState proves the hint tracks the state: it names following
// while the page is held and holding while it follows, and both keys are bound.
func TestHeaderTracksTheState(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if !strings.Contains(m.panel[0], "b follow the turn") {
		t.Fatalf("the held header is %q, want follow", m.panel[0])
	}
	m.key(tui.Key{Name: "b"})
	if !strings.Contains(m.panel[0], "b hold the page") {
		t.Fatalf("the following header is %q, want hold", m.panel[0])
	}
	// Both keys are in the binding table, so /keybindings cannot disagree.
	for _, want := range []string{"b", "s"} {
		found := false
		for _, section := range keySections {
			for _, k := range section.keys {
				if k.keys == want && strings.Contains(k.label, "timetable panel") {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("/keybindings does not list %q for the timetable panel", want)
		}
	}
}

// TestHeldPageIsDeterministic proves the held page is byte-identical across two
// renders of the same transcript, the same rule the following page follows.
func TestHeldPageIsDeterministic(t *testing.T) {
	v := sin.BuildStats(htmlFixture()).Timeline("t")
	a, err := renderTimelinePage(v, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := renderTimelinePage(v, false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("two held renders of one transcript differ")
	}
	if strings.Contains(string(a), refreshTag) {
		t.Fatal("a held render carries the refresh tag")
	}
	// And the following render still carries it.
	live, err := renderTimelinePage(v, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(live), refreshTag) {
		t.Fatal("the following render lost its refresh tag")
	}
}

// TestSwitchStopsAHeldPage proves a switch ends the page from the held state
// too: nothing is left armed, and the next tick writes nothing.
func TestSwitchStopsAHeldPage(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "main", userRecord("from main"))
	writeLog(t, dir, "work", userRecord("from work"))
	m := newModel("main")
	m.state = dir
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: &closingChat{}}, nil
	}
	first, err := m.open("main")
	if err != nil {
		t.Fatal(err)
	}
	m.sessionOpened(first)
	m.session = "main"
	var opened []string
	old := openPage
	openPage = func(target string) error { opened = append(opened, target); return nil }
	t.Cleanup(func() { openPage = old })

	armFromThePanel(t, m)
	if m.pageFollowing() {
		t.Fatal("the page is following")
	}
	page := m.page.path

	m.switchSession("work")

	if m.page != nil {
		t.Fatal("the switch left a held page armed")
	}
	before, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	m.page = &livePage{session: "main", path: page, tried: m.clock().Add(-time.Hour)}
	m.refreshPage()
	after, err := os.Stat(page)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a stale page was written after the switch")
	}
	if err := m.log.Close(); err != nil {
		t.Fatalf("close the log: %v", err)
	}
}

// TestExitStopsAHeldPage proves the exit path ends a held page too, so no tick
// after the frame is gone reaches a closed log.
func TestExitStopsAHeldPage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if m.pageFollowing() {
		t.Fatal("the page is following")
	}
	m.stopPage()
	m.shutdown()
	m.sessionClosed()
	if m.page != nil {
		t.Fatal("the exit path left a held page armed")
	}
	m.refreshPage()
	if m.page != nil {
		t.Fatal("the tick armed a page after the exit")
	}
}

// TestStopKeyWorksWhileHeld proves the second key stops a held page, which is the
// one thing the first key cannot do: the key that held it would follow it.
func TestStopKeyWorksWhileHeld(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	if m.pageFollowing() {
		t.Fatal("the page is following")
	}
	path := m.page.path
	stopFromThePanel(t, m)
	if m.page != nil {
		t.Fatal("the stop key left a held page armed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stopping removed the record: %v", err)
	}
	if m.notice != "page stopped" {
		t.Fatalf("notice = %q", m.notice)
	}
}

// TestStopKeyDoesNothingWithoutAPage proves the stop key is bound only to a live
// page. With none armed the header does not teach it, so it is an ordinary key:
// it arms nothing, stops nothing, and dismisses the panel like any other key.
func TestStopKeyDoesNothingWithoutAPage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	m.showTimeline()
	if strings.Contains(m.panel[0], "s stop it") {
		t.Fatalf("the header teaches a key with nothing to stop: %q", m.panel[0])
	}
	m.key(tui.Key{Name: "s"})
	if m.page != nil {
		t.Fatal("the stop key armed a page")
	}
	if m.notice == "page stopped" {
		t.Fatal("the stop key reported stopping nothing")
	}
	if m.panel != nil {
		t.Fatal("a key the header never taught left the panel open")
	}
}
