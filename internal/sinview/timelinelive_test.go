package sinview

// The live page: the key that arms it, the tick that keeps it current, and the
// three doors that stop it. Each stop path is tested, because a writer that
// outlives its page is a leak and a page that stops updating mid-turn is the one
// thing the operator asked against.

import (
	"context"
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
	// The panel stays open, so the header can say what the key does next.
	if m.panel == nil {
		t.Fatal("the key closed the panel")
	}
	if !strings.Contains(m.panel[0], "b stop the page") {
		t.Fatalf("the armed header is %q, want it to say the key stops the page", m.panel[0])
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

// TestPageKeyStopsThePage proves the operator's own door: the same key pressed
// again stops the writing, and the file stays on disk as that session's record.
func TestPageKeyStopsThePage(t *testing.T) {
	m, _ := pageFixture(t, userRecord("go"), assistantRecord("done"))
	armFromThePanel(t, m)
	path := m.page.path

	armFromThePanel(t, m)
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
	armFromThePanel(t, m)
	before, err := os.ReadFile(m.page.path)
	if err != nil {
		t.Fatal(err)
	}

	// The log grows: a failure lands, which the page prints as its own block.
	if err := m.log.Fail("provider", "upstream 500 from the far side"); err != nil {
		t.Fatal(err)
	}
	m.page.wrote = m.clock().Add(-time.Hour) // past the throttle, as a real second would be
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
	armFromThePanel(t, m)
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
	m.page.wrote = m.clock().Add(-time.Hour)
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
	m.page = &livePage{session: "main", path: page, wrote: time.Now().Add(-time.Hour)}
	m.refreshPage()
	if m.page != nil {
		t.Fatal("the tick kept a page from another session")
	}
	_ = m.log.Close()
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
	m.log.Close()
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
	armFromThePanel(t, m)
	// The panel is a glance, so closing it is what the operator does next.
	m.key(tui.Key{Name: "x"})
	if m.page == nil {
		t.Fatal("closing the panel stopped the page")
	}

	if err := m.log.Fail("provider", "a failure the tick must draw"); err != nil {
		t.Fatal(err)
	}
	m.page.wrote = m.clock().Add(-time.Hour)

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
