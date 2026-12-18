package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/keymap"
	"dm/internal/plan"
)

// markedEnv answers the marker a command carries.
func markedEnv(v string) func(string) string {
	return func(name string) string {
		if name == harnessEnv {
			return v
		}
		return ""
	}
}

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
	if got := detectHarness(40, tree.at, noEnv); got != plan.HarnessPi {
		t.Fatalf("detected %q, want %q", got, plan.HarnessPi)
	}
}

func TestDetectHarnessPicksSinAncestry(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/home/b/.local/bin/dm", "sin", "-s", "dungeon"}, PPID: 38},
		38: {Argv: []string{"/usr/bin/zsh"}, PPID: 1},
	}
	if got := detectHarness(40, tree.at, noEnv); got != plan.HarnessSin {
		t.Fatalf("detected %q, want %q", got, plan.HarnessSin)
	}
}

// A sin binary outside dm is sin too.
func TestDetectHarnessPicksABareSin(t *testing.T) {
	tree := fakeTree{2: {Argv: []string{"/usr/local/bin/sin"}, PPID: 1}}
	if got := detectHarness(2, tree.at, noEnv); got != plan.HarnessSin {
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
	detected := detectHarness(40, tree.at, noEnv)
	if detected != "" {
		t.Fatalf("detected %q in a tree with no harness", detected)
	}
	if got := runHarness(plan.Plan{}, "", detected); got != plan.HarnessPi {
		t.Fatalf("no harness runs %q, want pi", got)
	}
}

// A name the walk cannot read ends the walk without a guess.
func TestDetectHarnessStopsWhenAProcessIsGone(t *testing.T) {
	tree := fakeTree{40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39}}
	if got := detectHarness(40, tree.at, noEnv); got != "" {
		t.Fatalf("detected %q past a missing parent", got)
	}
}

// A marker sin put on the command beats an empty walk: the command runs in a
// shelf pane, so sin is not an ancestor.
func TestTheSinMarkerBeatsAnEmptyWalk(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/usr/bin/dm", "__pane", "--id", "w1p1"}, PPID: 1},
	}
	if got := detectHarness(40, tree.at, markedEnv(plan.HarnessSin)); got != plan.HarnessSin {
		t.Fatalf("detected %q, want the marker %q", got, plan.HarnessSin)
	}
}

// A marker of pi beats a walk that would say sin. The plan field still beats
// both, which runHarness keeps.
func TestThePiMarkerBeatsASinWalk(t *testing.T) {
	tree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/usr/bin/dm", "sin", "-s", "dungeon"}, PPID: 1},
	}
	detected := detectHarness(40, tree.at, markedEnv(plan.HarnessPi))
	if detected != plan.HarnessPi {
		t.Fatalf("detected %q, want the marker %q", detected, plan.HarnessPi)
	}
	if got := runHarness(plan.Plan{Harness: plan.HarnessSin}, "", detected); got != plan.HarnessSin {
		t.Fatalf("the plan field lost to the marker: %q", got)
	}
}

// A stray value is not a refusal: it falls through to the walk.
func TestAnUnknownMarkerFallsThroughToTheWalk(t *testing.T) {
	sinTree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/usr/bin/dm", "sin", "-s", "dungeon"}, PPID: 1},
	}
	if got := detectHarness(40, sinTree.at, markedEnv("deno")); got != plan.HarnessSin {
		t.Fatalf("detected %q, want the walk's %q", got, plan.HarnessSin)
	}
	emptyTree := fakeTree{
		40: {Argv: []string{"/usr/bin/zsh"}, PPID: 39},
		39: {Argv: []string{"/usr/bin/dm", "__pane"}, PPID: 1},
	}
	if got := detectHarness(40, emptyTree.at, markedEnv("deno")); got != "" {
		t.Fatalf("detected %q past an unknown marker", got)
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
			got := runHarness(plan.Plan{Harness: c.field}, "", c.detected)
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

// planConfig builds the config a test hands the seam, so the harness rule runs
// against a real parsed node instead of a written file.
func planConfig(t *testing.T, src string) *keymap.Config {
	t.Helper()
	cfg, err := keymap.ParseConfig(src)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	return cfg
}

// withDefaultConfig points the config seam at cfg for one test and restores the
// real loader when the test ends.
func withDefaultConfig(t *testing.T, cfg *keymap.Config) {
	t.Helper()
	prev := loadDefaultConfig
	loadDefaultConfig = func() *keymap.Config { return cfg }
	t.Cleanup(func() { loadDefaultConfig = prev })
}

// TestPlanHarnessNodeBeatsDetection proves the plan-harness node the config
// carries chooses the harness when the plan names none, and that detection is
// not consulted at all: a detection that would have said something else says
// nothing, and no note is printed.
func TestPlanHarnessNodeBeatsDetection(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		config   string
		detected string
		want     string
	}{
		{"config sin, silent plan, no harness in the tree", "", "sin", "", plan.HarnessSin},
		{"config sin beats detected pi", "", "sin", plan.HarnessPi, plan.HarnessSin},
		{"plan field pi beats config sin", plan.HarnessPi, "sin", "", plan.HarnessPi},
		{"config pi with detected sin", "", "pi", plan.HarnessSin, plan.HarnessPi},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withDefaultConfig(t, planConfig(t, `plan-harness "`+c.config+`"`))
			p := plan.Plan{Encounter: "enc", Harness: c.field}
			detect := func() string {
				t.Errorf("detection ran with the config node %q set", c.config)
				return c.detected
			}
			name, note := planHarnessForRun(p, planHarnessDefault(), detect)
			if name != c.want {
				t.Fatalf("harness = %q, want %q", name, c.want)
			}
			if note != "" {
				t.Fatalf("note = %q, want none when the config node chose", note)
			}
		})
	}
}

// TestNoPlanHarnessNodeKeepsDetection proves an absent node leaves the existing
// rule: detection picks the harness, a sin result prints its note, and an empty
// tree falls to pi.
func TestNoPlanHarnessNodeKeepsDetection(t *testing.T) {
	withDefaultConfig(t, planConfig(t, `prefix "ctrl+b"`))
	if got := planHarnessDefault(); got != "" {
		t.Fatalf("planHarnessDefault() = %q, want no node", got)
	}
	p := plan.Plan{Encounter: "enc"}
	name, note := planHarnessForRun(p, planHarnessDefault(), func() string { return plan.HarnessSin })
	if name != plan.HarnessSin {
		t.Fatalf("harness = %q, want the detected %q", name, plan.HarnessSin)
	}
	if note != "enc: harness sin, detected from this process\n" {
		t.Fatalf("note = %q, want the detection line", note)
	}
	name, note = planHarnessForRun(p, planHarnessDefault(), func() string { return "" })
	if name != plan.HarnessPi {
		t.Fatalf("harness = %q, want pi", name)
	}
	if note != "" {
		t.Fatalf("note = %q, want none for the pi default", note)
	}
}

// A config that cannot be read is the empty node, never a spawn failure. The
// seam hands a nil config, which is what a failed load leaves behind.
func TestAnUnreadableConfigIsTheEmptyNode(t *testing.T) {
	withDefaultConfig(t, nil)
	if got := planHarnessDefault(); got != "" {
		t.Fatalf("planHarnessDefault() = %q, want no node", got)
	}
}

// A spawn reads the plan-harness node without touching any config state file.
// The config dir holds a valid config.kdl and a config.kdl.error left by a
// failed load, and one spawn-path read must leave both, and a config.kdl.good
// absent: the loaders write those files, so this read does not use them.
func TestTheSpawnPathConfigReadTouchesNoConfigStateFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "dm")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(cfgDir, "config.kdl")
	if err := os.WriteFile(path, []byte("plan-harness \"sin\"\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(path+".error", []byte("line 9: unknown node \"x\"\n"), 0o600); err != nil {
		t.Fatalf("write config error: %v", err)
	}
	if got := planHarnessDefault(); got != "sin" {
		t.Fatalf("planHarnessDefault() = %q, want sin", got)
	}
	if _, err := os.Stat(path + ".error"); err != nil {
		t.Fatalf("the read removed config.kdl.error: %v", err)
	}
	if _, err := os.Stat(path + ".good"); !os.IsNotExist(err) {
		t.Fatalf("the read wrote config.kdl.good (stat err %v)", err)
	}
}

// A config that does not parse, with no good copy beside it, is the empty node
// and still touches nothing.
func TestABrokenConfigFileIsTheEmptyNode(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "dm")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(cfgDir, "config.kdl")
	if err := os.WriteFile(path, []byte("plan-harness \"sin\"\nthis is not a node\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if got := planHarnessDefault(); got != "" {
		t.Fatalf("planHarnessDefault() = %q, want the empty node", got)
	}
	if _, err := os.Stat(path + ".good"); !os.IsNotExist(err) {
		t.Fatalf("the read wrote config.kdl.good (stat err %v)", err)
	}
	if _, err := os.Stat(path + ".error"); !os.IsNotExist(err) {
		t.Fatalf("the read wrote config.kdl.error (stat err %v)", err)
	}
}

// A missing config file is the empty node.
func TestAMissingConfigFileIsTheEmptyNode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got := planHarnessDefault(); got != "" {
		t.Fatalf("planHarnessDefault() = %q, want the empty node", got)
	}
}

// A broken config with a good copy beside it gives the node the good copy
// holds, the same answer the server and the client read, and the read writes
// neither state file.
func TestABrokenConfigWithAGoodCopyGivesTheGoodNodesHarness(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Join(dir, "dm")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(cfgDir, "config.kdl")
	if err := os.WriteFile(path, []byte("this is not a node\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(path+".good", []byte("plan-harness \"sin\"\n"), 0o600); err != nil {
		t.Fatalf("write good copy: %v", err)
	}
	if got := planHarnessDefault(); got != "sin" {
		t.Fatalf("planHarnessDefault() = %q, want the good copy's sin", got)
	}
	if _, err := os.Stat(path + ".error"); !os.IsNotExist(err) {
		t.Fatalf("the read wrote config.kdl.error (stat err %v)", err)
	}
	data, err := os.ReadFile(path + ".good")
	if err != nil {
		t.Fatalf("the read removed config.kdl.good: %v", err)
	}
	if string(data) != "plan-harness \"sin\"\n" {
		t.Fatalf("the good copy = %q, want it untouched", data)
	}
}
