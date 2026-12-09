package rail

// A live check reads back a frame a real client painted inside a pty. The
// capture is made with `script`, which records the client's bytes, and this test
// replays them through the terminal emulator the client's own VT uses, so the
// cells can be read as rows instead of escape sequences.

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"

	"dm/internal/vt"
)

// TestReadCapturedFrame replays a captured client frame and logs every row. It
// runs only when DM_FRAME names the capture, so the suite never depends on one.
// DM_FRAME_COLS and DM_FRAME_ROWS give the pty's size, 100 by 140 by default.
func TestReadCapturedFrame(t *testing.T) {
	path := os.Getenv("DM_FRAME")
	if path == "" {
		t.Skip("DM_FRAME names no captured client frame")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = scriptPayload(b)
	w := frameSize(t, "DM_FRAME_COLS", 100)
	h := frameSize(t, "DM_FRAME_ROWS", 140)
	term := vt.NewTerm(w, h)
	term.Write(b)
	term.Flush()
	rows := make([]string, h)
	for y := range rows {
		rows[y] = strconv.Itoa(y) + "|" + strings.TrimRight(term.Grid().Text(y), " ")
	}
	t.Logf("frame %s at %dx%d:\n%s", path, w, h, strings.Join(rows, "\n"))
}

// scriptPayload is the client's bytes inside a `script` capture. script writes
// its own prologue and epilogue into the recorded file, and their newlines
// scroll the screen the client painted, so the reader drops both: the payload
// runs from the first escape to whichever comes first, the client's leave of
// the alternate screen or the epilogue's Script done line. A clean detach
// leaves the alternate screen on the way out, and that restores the empty
// screen the client found, so replaying past it would read a blank frame
// instead of the frame the client painted.
func scriptPayload(b []byte) []byte {
	if i := bytes.IndexByte(b, 0x1b); i > 0 {
		b = b[i:]
	}
	for _, end := range [][]byte{[]byte("\x1b[?1049l"), []byte("\nScript done")} {
		if i := bytes.Index(b, end); i >= 0 {
			b = b[:i]
		}
	}
	return b
}

// frameSize is one dimension of the captured pty, or def when unset or bad.
func frameSize(t *testing.T, env string, def int) int {
	t.Helper()
	s := os.Getenv(env)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		t.Fatalf("%s = %q, want a positive size", env, s)
	}
	return n
}
