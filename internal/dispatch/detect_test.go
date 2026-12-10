package dispatch

import (
	"os"
	"strings"
	"testing"

	"dm/internal/plan"
)

// fakeTree is a process tree a test hands the walk, so the harness rule is
// proved without building processes.
type fakeTree map[int]Process

func (f fakeTree) at(pid int) (Process, bool) {
	p, ok := f[pid]
	return p, ok
}

func TestDetectHarnessPicksPiAncestry(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"pi"}, PPID: 38},
		38: {Argv: []string{"/usr/bin/dm", "__pane", "--id", "w1p1"}, PPID: 1},
		1:  {Argv: []string{"/sbin/init"}, PPID: 0},
	}
	if got := detectHarness(40, tree.at); got != plan.HarnessPi {
		t.Fatalf("detected %q, want %q", got, plan.HarnessPi)
	}
}

func TestDetectHarnessPicksSinAncestry(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/home/b/.local/bin/dm", "sin", "-s", "dungeon"}, PPID: 38},
		38: {Argv: []string{"/usr/bin/zsh"}, PPID: 1},
	}
	if got := detectHarness(40, tree.at); got != plan.HarnessSin {
		t.Fatalf("detected %q, want %q", got, plan.HarnessSin)
	}
}

// A sin binary outside dm is sin too.
func TestDetectHarnessPicksABareSin(t *testing.T) {
	tree := fakeTree{2: {Argv: []string{"/usr/local/bin/sin"}, PPID: 1}}
	if got := detectHarness(2, tree.at); got != plan.HarnessSin {
		t.Fatalf("detected %q, want %q", got, plan.HarnessSin)
	}
}

func TestNoHarnessInTheTreePicksPi(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/usr/bin/dm", "__pane", "--id", "w1p1"}, PPID: 38},
		38: {Argv: []string{"/usr/bin/dm", "__server", "-s", "main"}, PPID: 1},
		1:  {Argv: []string{"/sbin/init"}, PPID: 0},
	}
	detected := detectHarness(40, tree.at)
	if detected != "" {
		t.Fatalf("detected %q in a tree with no harness", detected)
	}
	if got := runHarness(plan.Plan{}, detected); got != plan.HarnessPi {
		t.Fatalf("no harness runs %q, want pi", got)
	}
}

// A name the walk cannot read ends the walk without a guess.
func TestDetectHarnessStopsWhenAProcessIsGone(t *testing.T) {
	tree := fakeTree{40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39}}
	if got := detectHarness(40, tree.at); got != "" {
		t.Fatalf("detected %q past a missing parent", got)
	}
}

func TestExplicitHarnessBeatsDetection(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		detected string
		want     string
	}{
		{"explicit pi under sin", plan.HarnessPi, plan.HarnessSin, plan.HarnessPi},
		{"explicit sin under pi", plan.HarnessSin, plan.HarnessPi, plan.HarnessSin},
		{"silent plan under sin", "", plan.HarnessSin, plan.HarnessSin},
		{"silent plan under pi", "", plan.HarnessPi, plan.HarnessPi},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runHarness(plan.Plan{Harness: c.field}, c.detected)
			if got != c.want {
				t.Fatalf("run harness = %q, want %q", got, c.want)
			}
		})
	}
}

// One line names a harness detection moved. A plan that names one, and the pi
// default, say nothing.
func TestDetectedNoteOnlySpeaksWhenItChangesTheHarness(t *testing.T) {
	p := plan.Plan{Encounter: "enc"}
	note := detectedNote(p, plan.HarnessSin)
	if note != "enc: harness sin, detected from this process\n" {
		t.Fatalf("note = %q", note)
	}
	if note := detectedNote(p, plan.HarnessPi); note != "" {
		t.Fatalf("a pi result spoke: %q", note)
	}
	if note := detectedNote(plan.Plan{Encounter: "enc", Harness: plan.HarnessPi}, plan.HarnessSin); note != "" {
		t.Fatalf("an explicit harness let detection speak: %q", note)
	}
}

// The real reader sees this process: its argv is here and it has a parent.
func TestProcAtReadsThisProcess(t *testing.T) {
	p, ok := procAt(os.Getpid())
	if !ok {
		t.Skip("no /proc on this host")
	}
	if len(p.Argv) == 0 || !strings.Contains(p.Argv[0], "dispatch") {
		t.Fatalf("argv = %v, want this test binary", p.Argv)
	}
	if p.PPID <= 0 {
		t.Fatalf("ppid = %d, want the test runner", p.PPID)
	}
}

// A dm pane and a dm server are not harnesses, and neither is a name that
// merely starts with one.
func TestHarnessOfIgnoresOtherPrograms(t *testing.T) {
	for _, argv := range [][]string{
		{"/usr/bin/dm", "__pane", "--id", "w1p1"},
		{"/usr/bin/dm", "__server"},
		{"/usr/bin/sinview"},
		{"/usr/bin/pi-helper"},
		{},
		{""},
	} {
		if got := harnessOf(argv); got != "" {
			t.Fatalf("harnessOf(%v) = %q, want nothing", argv, got)
		}
	}
}
