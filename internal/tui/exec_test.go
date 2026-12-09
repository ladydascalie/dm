package tui

// The exec path's tests: the loop hands the terminal to a program, and the
// program, not the loop's reader, gets what is typed while it runs. The
// program here is the test binary itself, re-executed: it reads one line from
// the terminal and writes it to a file, so the answer is the keystroke the
// operator sent and nothing else.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeExecRun marks the re-executed test binary. The other two name the file
// the fake program writes first, and the file it writes the line it read to.
const (
	fakeExecRun   = "TUI_FAKE_EXEC"
	fakeExecOut   = "TUI_FAKE_EXEC_OUT"
	fakeExecReady = "TUI_FAKE_EXEC_READY"
)

// waitFile blocks until path exists and returns its contents.
func waitFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
	return ""
}

// waitNotice blocks until the view has the notice with want as its text.
func waitNotice(t *testing.T, v *stubView, want string) Notice {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n, ok := v.lastNotice().(Notice); ok && n.Text == want {
			return n
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the view never got the %q notice, it has %+v", want, v.lastNotice())
	return Notice{}
}

// TestFakeExecProgram is the program the loop runs, when the environment asks
// for it, and no test otherwise. It reads one line from the terminal, which is
// the loop's stdin, and writes it where the test can read it.
func TestFakeExecProgram(t *testing.T) {
	if os.Getenv(fakeExecRun) == "" {
		return
	}
	if path := os.Getenv(fakeExecReady); path != "" {
		_ = os.WriteFile(path, []byte("started"), 0o600)
	}
	var line []byte
	one := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				break
			}
			line = append(line, one[0])
			continue
		}
		if err != nil {
			break
		}
	}
	text := strings.TrimSuffix(string(line), "\r")
	if err := os.WriteFile(os.Getenv(fakeExecOut), []byte(text), 0o600); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// TestLoopGivesAProgramTheTerminalInput drives the program branch with a real
// line on the tty: the loop leaves the screen, the program reads, and the line
// reaches the file the program writes. A reader left parked on the tty takes
// the line instead, and the program waits for one that never comes.
func TestLoopGivesAProgramTheTerminalInput(t *testing.T) {
	ptmx, tty := openPTY(t)
	dir := t.TempDir()
	readyPath := filepath.Join(dir, "ready")
	outPath := filepath.Join(dir, "line")
	t.Setenv(fakeExecRun, "1")
	t.Setenv(fakeExecReady, readyPath)
	t.Setenv(fakeExecOut, outPath)

	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return []Cmd{{Exec: &Exec{
				Args: []string{os.Args[0], "-test.run=^TestFakeExecProgram$"},
				Done: "program done",
			}}}
		}
		return nil
	}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	// j asks for the program.
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	// The marker says the program is running and reading its stdin now.
	waitFile(t, readyPath)
	// The keystroke arrives while the program holds the terminal.
	if _, err := ptmx.Write([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, outPath); got != "hello" {
		t.Fatalf("the program read %q, want the line the terminal sent", got)
	}
	// A clean exit is the view's notice.
	if n := waitNotice(t, v, "program done"); n.Err != nil {
		t.Fatalf("a clean program left the error %v", n.Err)
	}
	// The reader is back on the same fd: one more key reaches the view.
	if _, err := ptmx.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "keys=2")

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("the loop left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled context did not end the loop")
	}
}

// TestLoopKeepsTheKeysAfterAProgramThatFailsToStart covers the other way out of
// the program branch: a program that cannot start is a notice with an error,
// and the terminal, the raw mode and the reader all come back.
func TestLoopKeepsTheKeysAfterAProgramThatFailsToStart(t *testing.T) {
	ptmx, tty := openPTY(t)
	missing := filepath.Join(t.TempDir(), "no-such-program")

	v := &stubView{cols: 80, rows: 24}
	v.onKey = func(v *stubView) []Cmd {
		if v.keys == 1 {
			return []Cmd{{Exec: &Exec{Args: []string{missing}, Fail: "program failed"}}}
		}
		return nil
	}

	out := &sink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, tty, out, io.Discard, time.Hour, v) }()

	out.waitFor(t, "frame 80x24")
	if _, err := ptmx.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	// The failure is the notice, with the reason on it.
	if n := waitNotice(t, v, "program failed"); n.Err == nil {
		t.Fatal("a program that could not start left no error")
	}
	// A key after it still reaches the view: the reader was started again.
	if _, err := ptmx.Write([]byte("k")); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "keys=2")

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("the loop left %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled context did not end the loop")
	}
	// The screen went out for the program and came back, then went out on exit.
	if n := strings.Count(out.String(), leaveScreen); n != 2 {
		t.Fatalf("the loop left the screen %d times, want the program's and the exit's: %q", n, out.String())
	}
}
