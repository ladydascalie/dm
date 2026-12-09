package sinview

// The input surface's tests: the wheel, the editor, and the clipboard image.
// None of them opens a terminal: the wheel reaches the model through the loop's
// own contract, and the editor and the clipboard are seams a test answers.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

// swapClipboard answers the clipboard with img, or with err from every reader.
func swapClipboard(t *testing.T, img []byte, err error) {
	t.Helper()
	lookPath, run := clipboardLookPath, clipboardRun
	clipboardLookPath = func(string) (string, error) { return "/usr/bin/wl-paste", nil }
	clipboardRun = func(string, ...string) ([]byte, error) { return img, err }
	t.Cleanup(func() { clipboardLookPath, clipboardRun = lookPath, run })
}

// wheelModel is a model over a long conversation, ready for the wheel.
func wheelModel(t *testing.T) *model {
	t.Helper()
	var recs []sin.Record
	for i := 0; i < 40; i++ {
		recs = append(recs, userRecord(fmt.Sprintf("turn %d", i)))
	}
	return modelFor(t, fakeLog(t, "main", recs...), 40, 12)
}

// TestHintBarNamesTheScrollKeys pins the ownership the operator is shown: the
// hint bar names the wheel's four keys at a common width, beside the keys that
// send and quit.
func TestHintBarNamesTheScrollKeys(t *testing.T) {
	m := modelFor(t, fakeLog(t, "main", userRecord("go")), 80, 24)
	l := m.layoutOf()
	footer := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")[l.footer]
	for _, want := range []string{"pgup/pgdown/home/end", "scroll", "enter", "quit"} {
		if !strings.Contains(footer, want) {
			t.Errorf("the hint bar is missing %q: %q", want, footer)
		}
	}
}

// TestWheelScrollsThreeRowsAndClamps pins the wheel: three rows a notch, the
// head clamped, and the tail followed at zero.
func TestWheelScrollsThreeRowsAndClamps(t *testing.T) {
	m := wheelModel(t)
	l := &live{m: m}

	if view := m.view(); !strings.Contains(view, "turn 39") {
		t.Fatalf("a fresh model does not follow the tail:\n%s", view)
	}
	max := m.maxOffset()
	if max <= wheelRows {
		t.Fatalf("the conversation scrolls only %d rows", max)
	}

	l.Mouse(tui.Mouse{Wheel: 1})
	if m.offset != wheelRows {
		t.Fatalf("one notch left offset %d, want %d", m.offset, wheelRows)
	}
	// A notch down at the tail is a no-op: the tail is not a row to leave.
	l.Mouse(tui.Mouse{Wheel: -1})
	if m.offset != 0 {
		t.Fatalf("a notch down from the tail left offset %d", m.offset)
	}

	for i := 0; i < max/wheelRows+2; i++ {
		l.Mouse(tui.Mouse{Wheel: 1})
	}
	if m.offset != max {
		t.Fatalf("the head clamps at %d, want %d", m.offset, max)
	}
	if view := m.view(); !strings.Contains(view, "turn 0") {
		t.Fatalf("the head does not show the oldest turn:\n%s", view)
	}

	for i := 0; i < max/wheelRows+2; i++ {
		l.Mouse(tui.Mouse{Wheel: -1})
	}
	if m.offset != 0 {
		t.Fatalf("the tail clamps at 0, left %d", m.offset)
	}
	if view := m.view(); !strings.Contains(view, "turn 39") {
		t.Fatalf("the tail does not follow again:\n%s", view)
	}
}

// TestFooterReportsTheScrollPosition pins the ownership the operator needs: the
// footer says how far up the transcript they are, and says nothing at the tail.
func TestFooterReportsTheScrollPosition(t *testing.T) {
	m := wheelModel(t)
	footer := func() string {
		l := m.layoutOf()
		return strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")[l.footer]
	}
	if got := footer(); strings.Contains(got, "↑") {
		t.Fatalf("the tail paints a scroll position: %q", got)
	}

	m.mouse(tui.Mouse{Wheel: 1})
	got := footer()
	if !strings.Contains(got, "↑ ") || !strings.Contains(got, "%") {
		t.Fatalf("the scrolled footer names no position: %q", got)
	}
	if strings.Contains(got, "↑ 0%") {
		t.Fatalf("one notch reads as no movement: %q", got)
	}

	for i := 0; i < 100; i++ {
		m.mouse(tui.Mouse{Wheel: 1})
	}
	for y, row := range m.frame() {
		if got := segment.SegCells(row.segs); got != m.cols {
			t.Fatalf("row %d is %d cells with the position on the footer, want %d", y, got, m.cols)
		}
	}
	if got := footer(); !strings.Contains(got, "↑ 100%") {
		t.Fatalf("the head does not read as 100%%: %q", got)
	}

	m.key(tui.Key{Name: "end"})
	if got := footer(); strings.Contains(got, "↑") {
		t.Fatalf("end left the position on the footer: %q", got)
	}
}

// TestEditorOpensThePromptAndFlattensTheFile pins ctrl+g: the line reaches a
// temp .md, the file's lines come back as one row, and the caret sits at its
// end.
func TestEditorOpensThePromptAndFlattensTheFile(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m := newModel("main")
	typeLine(m, "first draft")

	cmds := m.key(tui.Key{Name: "ctrl+g"})
	if len(cmds) != 1 || cmds[0].Exec == nil {
		t.Fatalf("ctrl+g asked for %+v, want one program", cmds)
	}
	args := cmds[0].Exec.Args
	path := args[len(args)-1]
	if !strings.HasSuffix(path, ".md") {
		t.Fatalf("the editor was given %q, want a .md file", path)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if b, err := os.ReadFile(path); err != nil || string(b) != "first draft" {
		t.Fatalf("the prefilled file is %q, %v", string(b), err)
	}

	// The editor rewrites the file, and the loop's notice brings it back.
	if err := os.WriteFile(path, []byte("one\ntwo\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.apply(tui.Notice{Text: cmds[0].Exec.Done})

	if got := string(m.prompt); got != "one two" {
		t.Fatalf("the editor left the line %q, want one two", got)
	}
	if m.caret != len(m.prompt) {
		t.Fatalf("the caret is at %d, want the end %d", m.caret, len(m.prompt))
	}
	if m.noticeErr {
		t.Fatalf("a clean edit left the notice %q", m.notice)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the temp file survived the edit: %v", err)
	}
}

// TestEditorArgsFallsBack pins the ladder: $EDITOR, then $VISUAL, then vi, with
// flags travelling beside the file.
func TestEditorArgsFallsBack(t *testing.T) {
	t.Setenv("EDITOR", "nvim -f")
	t.Setenv("VISUAL", "code")
	if got := strings.Join(editorArgs("/tmp/p.md"), "\x00"); got != "nvim\x00-f\x00/tmp/p.md" {
		t.Fatalf("editor argv = %q", got)
	}

	t.Setenv("EDITOR", "")
	if got := editorArgs("/tmp/p.md")[0]; got != "code" {
		t.Fatalf("the visual fallback is %q, want code", got)
	}

	t.Setenv("VISUAL", "")
	if got := editorArgs("/tmp/p.md")[0]; got != "vi" {
		t.Fatalf("the empty fallback is %q, want vi", got)
	}
}

// TestEditorFailureIsANotice pins the failure path: the line is untouched, the
// file is gone, and the footer says why.
func TestEditorFailureIsANotice(t *testing.T) {
	t.Setenv("EDITOR", "true")
	m := newModel("main")
	typeLine(m, "keep me")
	cmds := m.key(tui.Key{Name: "ctrl+g"})
	path := cmds[0].Exec.Args[len(cmds[0].Exec.Args)-1]

	m.apply(tui.Notice{Text: cmds[0].Exec.Fail, Err: errors.New("exit status 1")})

	if got := string(m.prompt); got != "keep me" {
		t.Fatalf("a failed editor changed the line to %q", got)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "editor: exit status 1") {
		t.Fatalf("the failure reads %q (err %v), want the editor's reason", m.notice, m.noticeErr)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the temp file survived the failure: %v", err)
	}
}

// TestCtrlVClipboardImageSavesAndAttaches pins the clipboard: the image lands
// under the temp root as image-N, the strip names it above the prompt, and the
// next turn carries its path.
func TestCtrlVClipboardImageSavesAndAttaches(t *testing.T) {
	t.Setenv("SIN_IMAGE_DIR", "")
	png := []byte("\x89PNG\r\n\x1a\nimage bytes")
	swapClipboard(t, png, nil)

	m := newModel("input-image")
	t.Cleanup(func() { _ = os.RemoveAll(imageDir(m.session)) })

	cmds := m.key(tui.Key{Name: "ctrl+v"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("ctrl+v asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())

	if len(m.images) != 1 {
		t.Fatalf("the clipboard left %d attachments, want 1", len(m.images))
	}
	want := filepath.Join(os.TempDir(), "sin-images", m.session, "image-1.png")
	if got := m.images[0]; got != want {
		t.Fatalf("the image landed at %q, want %q", got, want)
	}
	if b, err := os.ReadFile(want); err != nil || string(b) != string(png) {
		t.Fatalf("the saved image is %q, %v", string(b), err)
	}

	// The strip sits between the rule and the prompt and names the file.
	l := m.layoutOf()
	if l.strip < 0 || l.strip != l.prompt-1 {
		t.Fatalf("the strip row is %d, want the row above the prompt %d", l.strip, l.prompt-1)
	}
	lines := strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n")
	if got := lines[l.strip]; !strings.Contains(got, "image-1.png") || !strings.Contains(got, "ctrl+x") {
		t.Fatalf("the strip reads %q", got)
	}
	for y, row := range m.frame() {
		if got := segment.SegCells(row.segs); got != m.cols {
			t.Fatalf("row %d is %d cells with the strip open, want %d", y, got, m.cols)
		}
	}

	// The next turn carries the path, and the attachments are spent.
	chat := &fakeChat{}
	m.agent = chat
	typeLine(m, "what is this")
	cmd := m.key(tui.Key{Name: "enter"})
	m.apply(cmd[0].Read())
	if len(chat.images) != 1 || chat.images[0] != want {
		t.Fatalf("the turn carried %v, want %q", chat.images, want)
	}
	if len(m.images) != 0 {
		t.Fatalf("the sent attachments are still on the frame: %v", m.images)
	}
	if l := m.layoutOf(); l.strip != -1 {
		t.Fatalf("the strip survived the turn: row %d", l.strip)
	}
}

// TestCtrlVNumbersTheImages pins the name: a second paste is image-2, not an
// overwrite of the first.
func TestCtrlVNumbersTheImages(t *testing.T) {
	t.Setenv("SIN_IMAGE_DIR", "")
	swapClipboard(t, []byte("\x89PNG\r\n\x1a\n"), nil)
	m := newModel("input-numbered")
	t.Cleanup(func() { _ = os.RemoveAll(imageDir(m.session)) })

	for i := 0; i < 2; i++ {
		cmds := m.key(tui.Key{Name: "ctrl+v"})
		m.apply(cmds[0].Read())
	}
	if len(m.images) != 2 || !strings.HasSuffix(m.images[1], "image-2.png") {
		t.Fatalf("the second paste is %v", m.images)
	}
}

// TestCtrlXClearsTheAttachments pins the clear key: the image is dropped from
// the frame, and the prompt is untouched.
func TestCtrlXClearsTheAttachments(t *testing.T) {
	t.Setenv("SIN_IMAGE_DIR", "")
	swapClipboard(t, []byte("\x89PNG\r\n\x1a\n"), nil)
	m := newModel("input-cleared")
	t.Cleanup(func() { _ = os.RemoveAll(imageDir(m.session)) })
	typeLine(m, "a line")
	cmds := m.key(tui.Key{Name: "ctrl+v"})
	m.apply(cmds[0].Read())

	m.key(tui.Key{Name: "ctrl+x"})
	if len(m.images) != 0 {
		t.Fatalf("ctrl+x left %v", m.images)
	}
	if l := m.layoutOf(); l.strip != -1 {
		t.Fatalf("the strip survived ctrl+x: row %d", l.strip)
	}
	if got := string(m.prompt); got != "a line" {
		t.Fatalf("ctrl+x changed the line to %q", got)
	}
}

// TestNoImageIsANotice pins the empty clipboard: it is a notice, not a silent
// no-op, and nothing is attached.
func TestNoImageIsANotice(t *testing.T) {
	swapClipboard(t, nil, errors.New("nothing to paste"))
	m := newModel("main")
	cmds := m.key(tui.Key{Name: "ctrl+v"})
	m.apply(cmds[0].Read())
	if len(m.images) != 0 {
		t.Fatalf("an empty clipboard attached %v", m.images)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "no image on the clipboard") {
		t.Fatalf("the empty clipboard reads %q (err %v)", m.notice, m.noticeErr)
	}
}

// TestImageAloneCanBeSent pins the turn: an image with no line is still work the
// operator asked for.
func TestImageAloneCanBeSent(t *testing.T) {
	m := newModel("main")
	chat := &fakeChat{}
	m.agent = chat
	m.images = []string{"/tmp/sin-images/main/image-1.png"}
	cmds := m.key(tui.Key{Name: "enter"})
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("enter with an image asked for %+v, want one read", cmds)
	}
	m.apply(cmds[0].Read())
	if chat.calls != 1 || len(chat.images) != 1 || chat.input != "" {
		t.Fatalf("the turn saw %q and %v across %d calls", chat.input, chat.images, chat.calls)
	}
}

// TestImageTurnReachesTheProviderAsADataURL pins the wire: the path the
// clipboard saved is what the core turns into a data URL content part.
func TestImageTurnReachesTheProviderAsADataURL(t *testing.T) {
	t.Setenv("SIN_IMAGE_DIR", "")
	png := []byte("\x89PNG\r\n\x1a\nimage bytes")
	swapClipboard(t, png, nil)
	m := newModel("input-provider")
	t.Cleanup(func() { _ = os.RemoveAll(imageDir(m.session)) })

	cmds := m.key(tui.Key{Name: "ctrl+v"})
	m.apply(cmds[0].Read())
	if len(m.images) != 1 {
		t.Fatalf("the clipboard left %v", m.images)
	}
	path := m.images[0]

	body := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body <- string(b)
		// A refusal the client does not retry: the request is the evidence.
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"refused"}}`))
	}))
	defer srv.Close()

	c := &sin.Client{Key: "test", Model: "test/model", URL: srv.URL, HTTP: srv.Client()}
	_, _, err := c.Chat(t.Context(),
		[]sin.Message{{Role: "user", Content: "what is this", Images: []string{path}}}, nil, sin.StreamSink{})
	if err == nil {
		t.Fatal("the refused provider did not fail the call")
	}

	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	select {
	case got := <-body:
		if !strings.Contains(got, want) {
			t.Fatalf("the request carries no data URL %q:\n%s", want, got)
		}
		if !strings.Contains(got, `"role":"user"`) {
			t.Fatalf("the request lost the user message:\n%s", got)
		}
	default:
		t.Fatal("the provider received no request")
	}
}

// TestEditorThroughTheLoop drives ctrl+g on the real loop through a pty: the
// screen is handed to the editor, the editor's file comes back as one row, and
// the frame after the program paints that row.
func TestEditorThroughTheLoop(t *testing.T) {
	script := filepath.Join(t.TempDir(), "editor.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'one\\ntwo\\n' > \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", script)

	ptmx, tty := openPTY(t)
	m := modelFor(t, fakeLog(t, "main"), 80, 24)
	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, time.Hour, &live{m: m, mu: &sync.Mutex{}})
	}()

	out.waitFor(t, " · main · model")
	if _, err := ptmx.Write([]byte{0x07}); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "one two")
	if got := string(m.prompt); got != "one two" {
		t.Fatalf("the loop's editor left the line %q", got)
	}
	if _, err := ptmx.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
}

// TestWheelThroughTheLoop drives the wheel on the real loop through a pty: the
// sin view asks for the reports, the notches reach it, and the head of a long
// session comes into view with the footer naming the position.
func TestWheelThroughTheLoop(t *testing.T) {
	var recs []sin.Record
	for i := 0; i < 40; i++ {
		recs = append(recs, userRecord(fmt.Sprintf("turn %d", i)))
	}
	ptmx, tty := openPTY(t)
	m := modelFor(t, fakeLog(t, "main", recs...), 80, 24)
	out := &sink{}
	done := make(chan int, 1)
	go func() {
		done <- tui.Run(context.Background(), tty, out, io.Discard, time.Hour, &live{m: m, mu: &sync.Mutex{}})
	}()

	out.waitFor(t, "turn 39")
	if !strings.Contains(out.String(), "\x1b[?1000h") {
		t.Fatalf("the sin view did not ask for mouse reports:\n%q", out.String())
	}
	var wheel strings.Builder
	// A notch is three rows and the view clamps at the head, so send more
	// notches than the session has rows: the fixture does not have to know how
	// tall a turn paints, and the extra ones stop where the view stops.
	for i := 0; i < 4*len(recs); i++ {
		wheel.WriteString("\x1b[<64;10;5M")
	}
	if _, err := ptmx.Write([]byte(wheel.String())); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "turn 0")
	if !strings.Contains(out.String(), "↑ 100%") {
		t.Fatalf("the wheel did not clamp at the head, the footer has no position:\n%q", out.String())
	}
	if _, err := ptmx.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
}
