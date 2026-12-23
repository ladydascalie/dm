package sinview

// The /timebox command: set, clear and report the timebox the harness line
// carries. No terminal and no network: the loop is a stub that holds the
// duration the command set.

import (
	"context"
	"strings"
	"testing"
	"time"

	"dm/internal/sin"
)

// timeboxStub is a loop that carries a timebox: it records what /timebox set
// and refuses nothing, the way the real Agent's setter only refuses a negative.
type timeboxStub struct {
	d    time.Duration
	sets int
}

func (t *timeboxStub) TurnTyped(context.Context, string, string, []string) error { return nil }

func (t *timeboxStub) Timebox() time.Duration { return t.d }

func (t *timeboxStub) SetTimebox(d time.Duration) error {
	if d < 0 {
		return errNegativeTimebox
	}
	t.d, t.sets = d, t.sets+1
	return nil
}

// errNegativeTimebox stands in for the real setter's refusal.
var errNegativeTimebox = errorString("timebox -1m is negative")

type errorString string

func (e errorString) Error() string { return string(e) }

// timeboxModel is a frame whose loop carries a timebox.
func timeboxModel(t *testing.T, d time.Duration) (*model, *timeboxStub) {
	t.Helper()
	log := fakeLog(t, "main", userRecord("timebox it"), assistantRecord("ok"))
	m := modelFor(t, log, 100, 30)
	tb := &timeboxStub{d: d}
	m.agent = tb
	return m, tb
}

// TestTimeboxCommandSetsIt proves /timebox parses a Go duration, sets it once,
// and says so in the notice line.
func TestTimeboxCommandSetsIt(t *testing.T) {
	m, tb := timeboxModel(t, 0)

	m.command("/timebox 20m")
	if tb.d != 20*time.Minute || tb.sets != 1 {
		t.Fatalf("timebox = %v after %d sets, want 20m once", tb.d, tb.sets)
	}
	if m.notice != "timebox 20m" || m.noticeErr {
		t.Fatalf("notice = %q (err=%v), want the set value", m.notice, m.noticeErr)
	}

	m.command("/timebox 1h30m")
	if tb.d != 90*time.Minute {
		t.Fatalf("timebox = %v, want 1h30m", tb.d)
	}
	if m.notice != "timebox 1h30m" {
		t.Fatalf("notice = %q, want the compound duration named", m.notice)
	}
}

// TestTimeboxCommandReportsAndClears proves /timebox with no argument reports
// the value in force, and "off" clears it.
func TestTimeboxCommandReportsAndClears(t *testing.T) {
	m, tb := timeboxModel(t, 20*time.Minute)
	m.command("/timebox")
	if m.notice != "timebox 20m" || m.noticeErr {
		t.Fatalf("the report is %q (err=%v), want timebox 20m", m.notice, m.noticeErr)
	}

	m.command("/timebox off")
	if tb.d != 0 {
		t.Fatalf("timebox = %v, want off", tb.d)
	}
	if m.notice != "timebox off" || m.noticeErr {
		t.Fatalf("notice = %q (err=%v), want timebox off", m.notice, m.noticeErr)
	}

	// An unset timebox reports off, not an empty notice.
	m2, _ := timeboxModel(t, 0)
	m2.command("/timebox")
	if m2.notice != "timebox off" || m2.noticeErr {
		t.Fatalf("the report of an unset box is %q (err=%v), want timebox off", m2.notice, m2.noticeErr)
	}
}

// TestTimeboxCommandRefusesABadValue proves a value that is not a duration and
// not "off" is refused in the notice line with the accepted spellings, and the
// field is left alone.
func TestTimeboxCommandRefusesABadValue(t *testing.T) {
	m, tb := timeboxModel(t, 20*time.Minute)
	for _, bad := range []string{"wide", "-5m", "twenty"} {
		t.Run(bad, func(t *testing.T) {
			m.command("/timebox " + bad)
			if tb.sets != 0 {
				t.Fatalf("a bad value moved the timebox %d times", tb.sets)
			}
			if !m.noticeErr {
				t.Fatalf("a bad value is not an error notice: %q", m.notice)
			}
			for _, want := range []string{"20m", "1h30m", "off", bad} {
				if !strings.Contains(m.notice, want) {
					t.Errorf("the refusal is missing %q: %s", want, m.notice)
				}
			}
		})
	}
}

// TestTimeboxCommandClearsOnZero proves a zero duration is a second way to say
// off, not a set with a blank notice: "/timebox 0" clears the box and says so.
func TestTimeboxCommandClearsOnZero(t *testing.T) {
	for _, arg := range []string{"0", "0s", "-0m"} {
		t.Run(arg, func(t *testing.T) {
			m, tb := timeboxModel(t, 20*time.Minute)
			m.command("/timebox " + arg)
			if tb.d != 0 {
				t.Fatalf("timebox = %v, want off", tb.d)
			}
			if m.notice != "timebox off" || m.noticeErr {
				t.Fatalf("notice = %q (err=%v), want timebox off", m.notice, m.noticeErr)
			}
		})
	}
}

// TestTimeboxCommandNamesASubMinuteBoxInSeconds proves a box under a minute
// reads as the duration the operator typed, so the notice and the harness line
// never name a box as "0m".
func TestTimeboxCommandNamesASubMinuteBoxInSeconds(t *testing.T) {
	m, tb := timeboxModel(t, 0)
	m.command("/timebox 30s")
	if tb.d != 30*time.Second {
		t.Fatalf("timebox = %v, want 30s", tb.d)
	}
	if m.notice != "timebox 30s" || m.noticeErr {
		t.Fatalf("notice = %q (err=%v), want timebox 30s", m.notice, m.noticeErr)
	}
	m.command("/timebox")
	if m.notice != "timebox 30s" {
		t.Fatalf("the report is %q, want timebox 30s", m.notice)
	}
}

// TestTimeboxCommandRefusesUnderASecond proves the shortest box is one second:
// a sub-second value is refused with the same notice the other bad values get,
// and the field is left alone. One second itself is accepted.
func TestTimeboxCommandRefusesUnderASecond(t *testing.T) {
	m, tb := timeboxModel(t, 20*time.Minute)
	for _, bad := range []string{"500ms", "999ms", "1ms"} {
		t.Run(bad, func(t *testing.T) {
			m.command("/timebox " + bad)
			if tb.sets != 0 {
				t.Fatalf("a sub-second value moved the timebox %d times", tb.sets)
			}
			if !m.noticeErr {
				t.Fatalf("a sub-second value is not an error notice: %q", m.notice)
			}
			for _, want := range []string{"20m", "1h30m", "1s", "off", bad} {
				if !strings.Contains(m.notice, want) {
					t.Errorf("the refusal is missing %q: %s", want, m.notice)
				}
			}
		})
	}

	m2, tb2 := timeboxModel(t, 0)
	m2.command("/timebox 1s")
	if tb2.d != time.Second {
		t.Fatalf("timebox = %v, want 1s", tb2.d)
	}
	if m2.notice != "timebox 1s" || m2.noticeErr {
		t.Fatalf("notice = %q (err=%v), want timebox 1s", m2.notice, m2.noticeErr)
	}
}

// TestTimeboxCommandNeedsALoopThatCarriesIt proves a loop with no timebox says
// so rather than pretending.
func TestTimeboxCommandNeedsALoopThatCarriesIt(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 100, 30)
	m.agent = plainLoop{}
	m.command("/timebox 20m")
	if !m.noticeErr || !strings.Contains(m.notice, "timebox") {
		t.Fatalf("/timebox notice = %q, want the refusal", m.notice)
	}
}

// TestTimeboxCommandIsInTheTable proves the command is named once, in the table
// the picker lists and the line dispatches, and that it takes an argument.
func TestTimeboxCommandIsInTheTable(t *testing.T) {
	entry, ok := lookupCommand("/timebox")
	if !ok {
		t.Fatal("/timebox is not in the command table")
	}
	if entry.Hint == "" {
		t.Error("/timebox has no hint for the picker")
	}
	if !entry.Arg {
		t.Error("/timebox takes no argument, so the picker never opens its line")
	}
	// Not Reads: the command writes the session's timebox, so a turn in flight
	// refuses it like every other writing command.
	if readsCommand("/timebox 20m") || readsCommand("/timebox") {
		t.Error("readsCommand holds for /timebox, so a turn in flight runs it")
	}
}

// TestTimeboxOptionReachesTheLoop proves the run's timebox travels the same
// seam --rounds does: Options.Timebox into sin.Options, which is what the live
// view and the one-shot both build their loop from.
func TestTimeboxOptionReachesTheLoop(t *testing.T) {
	var prompts sin.Prompts
	opt := agentOptions(sin.Config{}, Options{Timebox: 20 * time.Minute}, &prompts)
	if opt.Timebox != 20*time.Minute {
		t.Fatalf("sin.Options.Timebox = %v, want 20m", opt.Timebox)
	}
	// No flag is no timebox, so the loop's default path is off.
	if got := agentOptions(sin.Config{}, Options{}, &prompts).Timebox; got != 0 {
		t.Fatalf("an unflagged run set Timebox %v, want 0", got)
	}
}
