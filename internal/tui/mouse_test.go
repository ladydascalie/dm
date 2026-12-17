package tui

// The mouse path's tests: the wheel decoder, the loop turning reports on for a
// view that asks, and the loop delivering a notch to that view alone.

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// TestMouseDecode is the report table. A report is one CSI sequence, so the
// decoder consumes it whole and never lets its digits reach a prompt. Every
// report that names an event names a cell; a wheel names no button.
func TestMouseDecode(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		want  Mouse
		mouse bool
	}{
		{"wheel up", "\x1b[<64;10;5M", Mouse{Wheel: 1, Col: 10, Row: 5, Button: -1}, true},
		{"wheel down", "\x1b[<65;1;2M", Mouse{Wheel: -1, Col: 1, Row: 2, Button: -1}, true},
		{"shift wheel up", "\x1b[<68;3;4M", Mouse{Wheel: 1, Col: 3, Row: 4, Button: -1}, true},
		{"ctrl wheel down", "\x1b[<81;3;4M", Mouse{Wheel: -1, Col: 3, Row: 4, Button: -1}, true},
		{"wheel on a wide row", "\x1b[<64;200;60M", Mouse{Wheel: 1, Col: 200, Row: 60, Button: -1}, true},
		// A button report has no notch, and the final byte says press or release.
		{"left press", "\x1b[<0;3;4M", Mouse{Col: 3, Row: 4, Button: 0}, true},
		{"left release", "\x1b[<0;3;4m", Mouse{Col: 3, Row: 4, Button: 0, Release: true}, true},
		{"middle press", "\x1b[<1;3;4M", Mouse{Col: 3, Row: 4, Button: 1}, true},
		{"right press", "\x1b[<2;3;4M", Mouse{Col: 3, Row: 4, Button: 2}, true},
		{"right release", "\x1b[<2;3;4m", Mouse{Col: 3, Row: 4, Button: 2, Release: true}, true},
		{"shift left press", "\x1b[<4;3;4M", Mouse{Col: 3, Row: 4, Button: 0}, true},
		{"meta right release", "\x1b[<10;3;4m", Mouse{Col: 3, Row: 4, Button: 2, Release: true}, true},
		// A motion, a dragged wheel, a horizontal wheel and a code naming no
		// button are not an event here: consumed, and nothing leaves the decoder.
		{"motion", "\x1b[<35;3;4M", Mouse{}, false},
		{"vertical drag", "\x1b[<96;3;4M", Mouse{}, false},
		{"horizontal wheel", "\x1b[<66;3;4M", Mouse{}, false},
		{"button three", "\x1b[<3;3;4M", Mouse{}, false},
		{"extended button", "\x1b[<128;3;4M", Mouse{}, false},
	}
	for _, c := range cases {
		k, n, ok := Decode([]byte(c.in))
		if !ok || n != len(c.in) {
			t.Errorf("%s: Decode(%q) = %d, %v; want the whole sequence", c.name, c.in, n, ok)
			continue
		}
		if k.Name != "" {
			t.Errorf("%s: the report also named the key %q", c.name, k.Name)
		}
		if !c.mouse {
			if k.Mouse != nil {
				t.Errorf("%s: Decode emitted %+v, want no event", c.name, k.Mouse)
			}
			continue
		}
		if k.Mouse == nil {
			t.Errorf("%s: Decode emitted no mouse event", c.name)
			continue
		}
		if got := *k.Mouse; got != c.want {
			t.Errorf("%s: decoded %+v, want %+v", c.name, got, c.want)
		}
	}

	// A report that arrives only in part waits for the rest of the sequence, so
	// a split read cannot type its digits.
	if _, n, ok := Decode([]byte("\x1b[<64;10;5")); ok || n != 0 {
		t.Fatalf("a partial report decoded as %d bytes, %v", n, ok)
	}
	// Keys beside a report are read in order, and the report keeps its place.
	keys, rest := DecodeAll([]byte("j\x1b[<64;2;3Mj"))
	if len(rest) != 0 {
		t.Fatalf("rest = %q, want none", rest)
	}
	if len(keys) != 3 || keys[0].Name != "j" || keys[2].Name != "j" || keys[1].Mouse == nil {
		t.Fatalf("keys = %+v, want j, a wheel, j", keys)
	}
}

// TestMouseReportMalformedIsConsumedWhole proves a sequence that carries the
// report's shape and no readable code emits no event, and that the bytes it
// consumes are the bytes it named: a malformed report never frees a digit to be
// typed into a prompt.
func TestMouseReportMalformedIsConsumedWhole(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
	}{
		// Too short to hold a code and three fields.
		{"too short", "\x1b[<0M"},
		{"one field", "\x1b[<0;3M"},
		{"two fields", "\x1b[<0;3;M"},
		// A code that is not a number.
		{"negative code", "\x1b[<-1;3;4M"},
	} {
		keys, rest := DecodeAll([]byte(c.in))
		if len(rest) != 0 {
			t.Errorf("%s: DecodeAll(%q) left %q unread", c.name, c.in, rest)
		}
		if len(keys) != 1 {
			t.Errorf("%s: DecodeAll(%q) = %d keys (%s), want one", c.name, c.in, len(keys), names(keys))
			continue
		}
		if keys[0].Mouse != nil || keys[0].Name != "" {
			t.Errorf("%s: Decode(%q) named %q or emitted %+v, want neither",
				c.name, c.in, keys[0].Name, keys[0].Mouse)
		}
	}
	// A field that is not a number is still a report by its shape: the decoder
	// measures it to its own terminator, names no event, and consumes it whole,
	// so no digit or letter of it reaches a prompt.
	for _, c := range []struct {
		name string
		in   string
	}{
		{"code not a number", "\x1b[<x;3;4M"},
		{"col not a number", "\x1b[<0;x;4M"},
		{"row not a number", "\x1b[<0;3;xM"},
	} {
		keys, rest := DecodeAll([]byte(c.in))
		if len(rest) != 0 {
			t.Errorf("%s: DecodeAll(%q) left %q unread", c.name, c.in, rest)
		}
		if len(keys) != 1 {
			t.Errorf("%s: DecodeAll(%q) = %d keys (%s), want one", c.name, c.in, len(keys), names(keys))
			continue
		}
		if keys[0].Mouse != nil || keys[0].Name != "" {
			t.Errorf("%s: Decode(%q) named %q or emitted %+v, want neither",
				c.name, c.in, keys[0].Name, keys[0].Mouse)
		}
	}
	// A report still arriving waits rather than splitting its fields.
	if _, n, ok := Decode([]byte("\x1b[<0;3;4")); ok || n != 0 {
		t.Errorf("a partial report decoded as %d bytes, %v", n, ok)
	}
	// A letter that is not a report's terminator does not end it early either.
	if _, n, ok := Decode([]byte("\x1b[<x;3")); ok || n != 0 {
		t.Errorf("a report with a letter in it decoded as %d bytes, %v", n, ok)
	}
}

// mouseView is a view that asks for the mouse, so the loop turns the reports on
// and hands it every notch.
type mouseView struct {
	stubView
	wheels []Mouse
}

func (v *mouseView) Mouse(m Mouse) []Cmd {
	v.wheels = append(v.wheels, m)
	return nil
}

// TestLoopEnablesMouseOnlyForAViewThatAsks: a view without MouseView paints the
// bytes it always painted, with no mouse transition anywhere.
func TestLoopEnablesMouseOnlyForAViewThatAsks(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd { return []Cmd{{Quit: true}} }

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	for _, unwanted := range []string{enterMouse, leaveMouse} {
		if strings.Contains(out.String(), unwanted) {
			t.Fatalf("a view without MouseView saw %q:\n%q", unwanted, out.String())
		}
	}
}

// TestLoopDeliversTheWheelToAMouseView drives the pty with a wheel report and
// pins the transitions: reports on before the first frame, and off before the
// screen goes back.
func TestLoopDeliversTheWheelToAMouseView(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &mouseView{stubView: stubView{cols: 80, rows: 24}}
	v.onKey = func(v *stubView) []Cmd { return []Cmd{{Quit: true}} }

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	// The report is on before the frame it starts.
	frame := strings.Index(out.String(), "frame 80x24")
	if on := strings.Index(out.String(), enterMouse); on < 0 || on > frame {
		t.Fatalf("the mouse was not enabled before the first frame:\n%q", out.String())
	}
	if _, err := ptmx.Write([]byte("\x1b[<64;10;5M")); err != nil {
		t.Fatal(err)
	}
	// The notch is one key in the same read path, so the quit after it cannot
	// overtake it.
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("the loop left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	if len(v.wheels) != 1 || v.wheels[0] != (Mouse{Wheel: 1, Col: 10, Row: 5, Button: -1}) {
		t.Fatalf("the view got %+v, want one wheel-up notch at 10,5", v.wheels)
	}
	got := out.String()
	off := strings.LastIndex(got, leaveMouse)
	if back := strings.Index(got[off:], leaveScreen); off < 0 || back < 0 {
		t.Fatalf("the screen went back before the mouse reports stopped:\n%q", got)
	}
}

// TestLoopDeliversAClickToAMouseView proves the loop hands a button press and
// its release to the view the way it hands it a wheel notch: the loop reads
// k.Mouse and asks nothing about which kind of report it was.
func TestLoopDeliversAClickToAMouseView(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &mouseView{stubView: stubView{cols: 80, rows: 24}}
	v.onKey = func(v *stubView) []Cmd { return []Cmd{{Quit: true}} }

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte("\x1b[<0;12;7M\x1b[<0;12;7m")); err != nil {
		t.Fatal(err)
	}
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}
	want := []Mouse{
		{Col: 12, Row: 7, Button: 0},
		{Col: 12, Row: 7, Button: 0, Release: true},
	}
	if len(v.wheels) != len(want) {
		t.Fatalf("the view got %+v, want a left press then its release", v.wheels)
	}
	for i, w := range want {
		if v.wheels[i] != w {
			t.Errorf("event %d = %+v, want %+v", i, v.wheels[i], w)
		}
	}
}

// TestLoopGivesAProgramAPlainTerminal: the mouse is stopped before the screen is
// handed to a program and started again after it comes back, so the program
// never reads a report meant for the view.
func TestLoopGivesAProgramAPlainTerminal(t *testing.T) {
	ptmx, tty := openPTY(t)
	v := &mouseView{stubView: stubView{cols: 80, rows: 24}}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return []Cmd{{Exec: &Exec{Args: []string{"true"}, Done: "done"}}}
		}
		return []Cmd{{Quit: true}}
	}

	out := &sink{}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	// The program's notice is not a frame; the frame after it is the proof the
	// screen came back.
	deadline := time.Now().Add(3 * time.Second)
	for strings.Count(out.String(), enterMouse) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := ptmx.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctrl+c did not quit the loop")
	}

	got := out.String()
	programAt := strings.Index(got, leaveScreen)
	if programAt < 0 {
		t.Fatalf("the program never took the screen:\n%q", got)
	}
	if off := strings.Index(got[:programAt], leaveMouse); off < 0 {
		t.Fatalf("the program took the screen with mouse reports on:\n%q", got)
	}
	// The screen came back, and so did the reports: two enterMouse transitions.
	if n := strings.Count(got, enterMouse); n != 2 {
		t.Fatalf("the mouse was enabled %d times, want before the frame and after the program:\n%q", n, got)
	}
	if n := strings.Count(got, leaveMouse); n != 2 {
		t.Fatalf("the mouse was stopped %d times, want for the program and on the way out:\n%q", n, got)
	}
}
