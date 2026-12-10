package fleet

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A pi lane's line is byte-identical to the line this build sent before the
// harness table existed: the env assignments, then pi and the flags LaneArgs
// built. A drift here is a lane that runs differently for no reason.
func TestPiLaunchLineIsUnchanged(t *testing.T) {
	h, err := HarnessFor("")
	if err != nil {
		t.Fatalf("the default harness is not pi: %v", err)
	}
	got := launchLine(h.Args(
		[]string{"DM_ENCOUNTER=enc", "DM_MINION=w1", "DM_UNIT=u1"},
		"worker", "", "/tmp/s",
	))
	want := `exec env 'DM_ENCOUNTER=enc' 'DM_MINION=w1' 'DM_UNIT=u1' 'pi' '--no-skills' '--no-mcp' '--tools' 'read,bash,edit,write' '--session-dir' '/tmp/s'`
	if got != want {
		t.Fatalf("pi line = %q, want %q", got, want)
	}
}

// An explicit pi is the same harness as an empty name.
func TestPiIsPiEitherWay(t *testing.T) {
	empty, _ := HarnessFor("")
	named, err := HarnessFor("pi")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"DM_ENCOUNTER=enc", "DM_MINION=w1", "DM_UNIT=u1"}
	if a, b := launchLine(empty.Args(env, "scout", "read,bash", "/tmp/s")),
		launchLine(named.Args(env, "scout", "read,bash", "/tmp/s")); a != b {
		t.Fatalf("empty name and pi differ:\n%s\n%s", a, b)
	}
}

// A sin lane runs dm sin and opens its own session by name, and carries the
// tools list untouched. sin does not enforce the list yet, but the lane still
// starts: the list rides the environment because dm sin's --tools is its report
// switch and refuses a value.
func TestSinLaunchLineNamesDmSin(t *testing.T) {
	h, err := HarnessFor("sin")
	if err != nil {
		t.Fatal(err)
	}
	got := launchLine(h.Args(
		[]string{"DM_ENCOUNTER=enc", "DM_MINION=w2", "DM_UNIT=u1"},
		"scout", "read,bash", "/tmp/sessions/w2",
	))
	want := `exec env 'DM_ENCOUNTER=enc' 'DM_MINION=w2' 'DM_UNIT=u1' 'DM_TOOLS=read,bash' 'dm' 'sin' '-s' 'enc-w2'`
	if got != want {
		t.Fatalf("sin line = %q, want %q", got, want)
	}
}

// The sin line names the session and never asks for the resume picker. --resume
// empties the session id and lists sessions, so -s is discarded, the brief
// lands in a fuzzy filter, and the unit hangs with no error. This pin keeps the
// picker door from coming back by hand.
func TestSinLaunchLineOpensTheSessionNotThePicker(t *testing.T) {
	h, err := HarnessFor("sin")
	if err != nil {
		t.Fatal(err)
	}
	got := launchLine(h.Args(
		[]string{"DM_ENCOUNTER=enc", "DM_MINION=w2", "DM_UNIT=u1"},
		"scout", "read,bash", "/tmp/sessions/w2",
	))
	if !strings.Contains(got, "'-s' 'enc-w2'") {
		t.Fatalf("sin line = %q, want it to open -s enc-w2", got)
	}
	for _, flag := range strings.Fields(got) {
		if flag == "--resume" || strings.Trim(flag, "'\"") == "--resume" {
			t.Fatalf("sin line = %q, want no --resume: the picker discards -s", got)
		}
	}
}

// The tools a plan names reach sin as the same string it would hand pi.
func TestSinForwardsTheToolsListUnchanged(t *testing.T) {
	h, _ := HarnessFor("sin")
	args := h.Args([]string{"DM_ENCOUNTER=enc", "DM_MINION=w2"}, "worker", "read,bash,edit", "/tmp/s")
	for _, a := range args {
		if strings.Contains(a, "DM_TOOLS=") {
			if a != "DM_TOOLS=read,bash,edit" {
				t.Fatalf("tools list = %q, want it unchanged", a)
			}
			return
		}
	}
	t.Fatalf("the sin lane carries no tools restriction: %v", args)
}

// A row with no argv builder is refused by name. The table cannot launch it
// with another harness's flags, because HarnessFor never hands one out.
func TestAHarnessRowWithoutABuilderIsRefused(t *testing.T) {
	harnesses["nobuilder"] = Harness{name: "nobuilder", binary: "nobuilder"}
	t.Cleanup(func() { delete(harnesses, "nobuilder") })

	_, err := HarnessFor("nobuilder")
	if err == nil || !strings.Contains(err.Error(), `harness "nobuilder" has no argv builder`) {
		t.Fatalf("HarnessFor(nobuilder) = %v, want the missing-builder refusal", err)
	}
}

// Every row the table actually carries answers a builder, so the refusal above
// is a guard, not the normal path.
func TestEveryTableRowHasABuilder(t *testing.T) {
	for name, h := range harnesses {
		if h.argv == nil {
			t.Fatalf("row %q has no argv builder", name)
		}
		if _, err := HarnessFor(name); err != nil {
			t.Fatalf("row %q is refused: %v", name, err)
		}
	}
}

// sin reports idle from its first painted frame, so it can answer the ready
// poll like pi does. Before it did, the poll settled on its first pass and a
// brief typed into sin landed in the field as a newline instead of being sent.
func TestSinReportsAStatus(t *testing.T) {
	sin, _ := HarnessFor("sin")
	pi, _ := HarnessFor("pi")
	if !sin.ReportsStatus() || !pi.ReportsStatus() {
		t.Fatalf("sin reports %v, pi reports %v, want both true", sin.ReportsStatus(), pi.ReportsStatus())
	}
}

// Both harnesses keep the full deadline, so a launch waits for the ready sign
// instead of typing into a program that has not taken its terminal yet.
func TestReportingHarnessesKeepTheWait(t *testing.T) {
	pi, _ := HarnessFor("pi")
	sin, _ := HarnessFor("sin")
	now := time.Unix(0, 0)
	for _, h := range []Harness{pi, sin} {
		if got, want := h.readyDeadline(now), now.Add(ReadyTimeout); !got.Equal(want) {
			t.Fatalf("%s deadline = %v, want %v", h.Name(), got, want)
		}
	}
}

// A row that never reports still settles at once. No row is like that today,
// so the test builds one: the quiet path is the fallback for a harness whose
// program has no status protocol, and it must not wait 30s for a sign that
// never comes.
func TestQuietHarnessSettlesWithoutTheWait(t *testing.T) {
	quiet := Harness{name: "quiet", reports: false}
	now := time.Unix(0, 0)
	if got := quiet.readyDeadline(now); !got.Equal(now) {
		t.Fatalf("quiet deadline = %v, want it to settle now", got)
	}
}

func TestUnknownHarnessIsRefused(t *testing.T) {
	if _, err := HarnessFor("gemini"); err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Fatalf("HarnessFor(gemini) = %v", err)
	}
}

// StartAgent resolves the harness before it dials the session, so a plan that
// names one this build does not carry touches nothing.
func TestStartAgentRefusesAnUnknownHarnessBeforeAnyCall(t *testing.T) {
	// A name dm's own session rule refuses: if StartAgent reached the backend,
	// the error would name the session instead.
	t.Setenv("DM_SESSION", "bad/name")
	err := New().StartAgent(context.Background(), Launch{
		Name: "w1", Harness: "gemini", Pane: "p1",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Fatalf("start = %v, want the harness refusal", err)
	}
}
