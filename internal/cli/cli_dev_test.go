package cli

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"dm/internal/dev"
	"dm/internal/devenv"
	"dm/internal/paths"
	"dm/internal/testutil"
	"dm/internal/wire"
)

// TestDevWithNoSubcommandPrintsTheList proves dm dev prints the group's
// subcommands instead of starting a command or dumping flags.
func TestDevWithNoSubcommandPrintsTheList(t *testing.T) {
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev"}); err != nil {
			t.Fatalf("dm dev: %v", err)
		}
	})
	for _, want := range []string{"dm dev ls", "dm dev port", "dm dev rm"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm dev does not name %q", want)
		}
	}
}

// TestDevHelpPrintsTheList proves every help spelling of the group prints the
// same list the bare verb does.
func TestDevHelpPrintsTheList(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		out := testutil.CaptureStdout(t, func() {
			if err := Run([]string{"dev", arg}); err != nil {
				t.Fatalf("dm dev %s: %v", arg, err)
			}
		})
		if !strings.Contains(out, "dm dev ls") {
			t.Errorf("dm dev %s does not name the subverbs", arg)
		}
	}
}

// TestDevRunsTheCommandVerbatim proves a command's own flags never reach dm's
// flag parser: the words after the command arrive unchanged.
func TestDevRunsTheCommandVerbatim(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "sh", "-c", `printf '%s\n' "$@"`, "sh", "-a", "-v"}); err != nil {
			t.Fatalf("dm dev sh: %v", err)
		}
	})
	if got := strings.TrimSpace(out); got != "-a\n-v" {
		t.Fatalf("dm dev sh printed %q, want the command's own flags intact", got)
	}
}

// TestDevEscapeRunsASubverbWordAsCommand proves -- strips the escape, so a
// command whose first word is a subverb still runs as the command.
func TestDevEscapeRunsASubverbWordAsCommand(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "--", "sh", "-c", "echo escaped"}); err != nil {
			t.Fatalf("dm dev -- sh: %v", err)
		}
	})
	if strings.TrimSpace(out) != "escaped" {
		t.Fatalf("dm dev -- sh printed %q, want the command's output", out)
	}
}

// TestDevFailedStartIsAnError proves a command that cannot be found fails
// before a record is written, so a typo leaves nothing in the registry.
func TestDevFailedStartIsAnError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	err := Run([]string{"dev", "no-such-command-anywhere"})
	if err == nil {
		t.Fatal("dm dev with a missing command was accepted")
	}
	if _, statErr := os.Stat(dev.DirAt(root)); statErr == nil {
		entries, _ := os.ReadDir(dev.DirAt(root))
		if len(entries) != 0 {
			t.Fatalf("a failed start left %d record(s)", len(entries))
		}
	}
}

// TestDevCommandExitCode proves the command's exit code leaves through
// os.Exit: a helper child runs the group, so the code reaches the parent
// process instead of ending the test.
func TestDevCommandExitCode(t *testing.T) {
	if os.Getenv("DM_TEST_DEV_EXIT") != "" {
		_ = Run([]string{"dev", "sh", "-c", "exit 7"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestDevCommandExitCode")
	cmd.Env = append(os.Environ(), "DM_TEST_DEV_EXIT=1", "DM_STATE="+t.TempDir())
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("dm dev sh -c 'exit 7' = %v, want an exit code", err)
	}
	if got := exitErr.ExitCode(); got != 7 {
		t.Fatalf("dm dev exited %d, want the command's 7", got)
	}
}

// TestDevPortValidatesTheNumber proves the port is checked before any socket
// evidence is read.
func TestDevPortValidatesTheNumber(t *testing.T) {
	for _, arg := range []string{"0", "65536", "nope"} {
		err := Run([]string{"dev", "port", arg})
		if err == nil || !strings.Contains(err.Error(), "1..65535") {
			t.Errorf("dm dev port %s = %v, want a range refusal", arg, err)
		}
	}
	if err := Run([]string{"dev", "port"}); err == nil || !strings.Contains(err.Error(), "needs a port") {
		t.Errorf("dm dev port without a number = %v, want a refusal", err)
	}
}

// TestDevRmRequiresStale proves rm never runs without --stale: a live record
// must not be dropped by a bare rm.
func TestDevRmRequiresStale(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	err := Run([]string{"dev", "rm"})
	if err == nil || !strings.Contains(err.Error(), "--stale") {
		t.Fatalf("dm dev rm = %v, want a --stale refusal", err)
	}
}

// TestDevLsEmptyPrintsAHeader proves ls with no records prints the table
// header and exits 0.
func TestDevLsEmptyPrintsAHeader(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "ls"}); err != nil {
			t.Fatalf("dm dev ls: %v", err)
		}
	})
	for _, want := range []string{"PID", "LIVE", "PORTS", "REPO", "WORKTREE", "BRANCH", "COMMAND"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm dev ls does not carry the %q column", want)
		}
	}
}

// TestDevListingJSONDistinguishesUnknownFromNone proves the one distinction the
// JSON makes: a platform that cannot answer prints null, a run that holds no
// listening socket prints [].
func TestDevListingJSONDistinguishesUnknownFromNone(t *testing.T) {
	for _, tc := range []struct {
		name  string
		known bool
		ports []int
		want  string
	}{
		{"unknown", false, nil, `"ports":null`},
		{"none", true, []int{}, `"ports":[]`},
		{"held", true, []int{8080}, `"ports":[8080]`},
	} {
		out := testutil.CaptureStdout(t, func() {
			if err := printDevListingsJSON([]devListing{{entry: dev.Entry{Record: dev.Record{PID: 1}}, known: tc.known, ports: tc.ports}}); err != nil {
				t.Fatalf("print JSON: %v", err)
			}
		})
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s ports printed %q, want %q", tc.name, out, tc.want)
		}
	}
}

// TestDevLsSortsByRepoThenStart proves the table order: repo first, start time
// within one repo.
func TestDevLsSortsByRepoThenStart(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := dev.DirAt(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 7, 19, 40, 0, 0, time.UTC)
	for name, rec := range map[string]dev.Record{
		"1001.json": {PID: 1001, Repo: "/b", Command: "second", Started: start},
		"1002.json": {PID: 1002, Repo: "/a", Command: "first", Started: start.Add(time.Minute)},
		"1003.json": {PID: 1003, Repo: "/a", Command: "early", Started: start},
	} {
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "ls"}); err != nil {
			t.Fatalf("dm dev ls: %v", err)
		}
	})
	early := strings.Index(out, "early")
	middle := strings.Index(out, "first")
	last := strings.Index(out, "second")
	if early < 0 || middle < 0 || last < 0 || early >= middle || middle >= last {
		t.Fatalf("dm dev ls order is not repo then start:\n%s", out)
	}
}

// TestDevLsSortsLiveBeforeStale proves the table's two bands: a live row leads
// even when its repo sorts last, and the stale rows keep repo then start.
func TestDevLsSortsLiveBeforeStale(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	start := time.Date(2026, 12, 7, 19, 40, 0, 0, time.UTC)
	lk, err := dev.Create(root, "2001.json", dev.Record{PID: 2001, Repo: "/z", Command: "live-run", Started: start})
	if err != nil {
		t.Fatalf("create the live record: %v", err)
	}
	defer func() { _ = lk.Release() }()
	defer func() { _ = dev.Remove(root, "2001.json") }()
	dir := dev.DirAt(root)
	for name, rec := range map[string]dev.Record{
		"3001.json": {PID: 3001, Repo: "/a", Command: "alpha-run", Started: start.Add(time.Minute)},
		"3002.json": {PID: 3002, Repo: "/a", Command: "beta-run", Started: start},
	} {
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "ls"}); err != nil {
			t.Fatalf("dm dev ls: %v", err)
		}
	})
	live := strings.Index(out, "live-run")
	early := strings.Index(out, "beta-run")
	late := strings.Index(out, "alpha-run")
	if live < 0 || early < 0 || late < 0 || live >= early || early >= late {
		t.Fatalf("dm dev ls order is not live then stale, repo then start:\n%s", out)
	}
}

// TestDevShelfRefusesOutsideAPane proves the shelf is a session surface: with
// no session or no pane there is nowhere to put the pane, and the refusal says
// which two names it needs.
func TestDevShelfRefusesOutsideAPane(t *testing.T) {
	for _, tc := range []struct{ session, pane string }{
		{"", "w1p1"},
		{"main", ""},
		{"", ""},
	} {
		t.Setenv("DM_SESSION", tc.session)
		t.Setenv("DM_PANE", tc.pane)
		err := Run([]string{"dev", "--shelf", "sleep", "1"})
		if err == nil || !strings.Contains(err.Error(), "DM_SESSION and DM_PANE") {
			t.Fatalf("dm dev --shelf with session %q and pane %q = %v, want the surface refusal", tc.session, tc.pane, err)
		}
	}
}

// TestDevShelfNeedsACommand proves the flag alone is an error: an empty pane
// would run nothing.
func TestDevShelfNeedsACommand(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p1")
	err := Run([]string{"dev", "--shelf"})
	if err == nil || !strings.Contains(err.Error(), "needs a command") {
		t.Fatalf("dm dev --shelf with no command = %v, want the refusal", err)
	}
}

// TestDevShelfSendsOneSplitRequest proves the verb is one split request: the
// caller's pane, the shelf and no-focus marks, no cwd, and an argv that runs
// this same binary under dm dev. The pane id answer prints bare, the way dm
// split prints it. An explicit -- lets a command word be --shelf itself.
func TestDevShelfSendsOneSplitRequest(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	var got wire.Msg
	startFakeServer(t, "main", func(_ net.Conn, req wire.Msg) (wire.Msg, bool) {
		got = req
		return wire.Msg{OK: true, Res: json.RawMessage(`{"pane":"w1p9"}`)}, true
	})
	out := captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "--", "--shelf"}); err != nil {
			t.Fatalf("dm dev --shelf -- --shelf: %v", err)
		}
	})
	if strings.TrimSpace(out) != "w1p9" {
		t.Fatalf("dm dev --shelf printed %q, want the pane id bare", out)
	}
	if got.Action != "split" || got.Target != "w1p2" || !got.Shelf || !got.NoFocus {
		t.Fatalf("dm dev --shelf sent %+v, want a shelf split of the caller's pane", got)
	}
	if got.Cwd != "" {
		t.Fatalf("dm dev --shelf sent cwd %q, want the pane's own folder", got.Cwd)
	}
	// The pane carries the folder and the command, so the shelf chip and the
	// rail row say which run it is instead of the pane id.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if want := paths.FolderName(cwd) + ": --shelf"; got.Name != want {
		t.Fatalf("dm dev --shelf sent name %q, want %q", got.Name, want)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "dev", "--shelf"}
	if len(got.Argv) != len(want) {
		t.Fatalf("argv = %v, want %v", got.Argv, want)
	}
	for i := range want {
		if got.Argv[i] != want[i] {
			t.Fatalf("argv = %v, want %v", got.Argv, want)
		}
	}
}

// TestDevShelfCarriesTheGroup proves --group rides the split as the pane's
// shelf group, the flag is not passed to the command the pane runs, and an
// explicit -- still lets --group be a command word.
func TestDevShelfCarriesTheGroup(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	var got wire.Msg
	startFakeServer(t, "main", func(_ net.Conn, req wire.Msg) (wire.Msg, bool) {
		got = req
		return wire.Msg{OK: true, Res: json.RawMessage(`{"pane":"w1p9"}`)}, true
	})
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "--group", "sin", "sleep", "1"}); err != nil {
			t.Fatalf("dm dev --shelf --group sin: %v", err)
		}
	})
	if got.Action != "split" || !got.Shelf || got.Group != "sin" {
		t.Fatalf("dm dev --shelf --group sin sent %+v, want a shelf split in group sin", got)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "dev", "sleep", "1"}
	if strings.Join(got.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v, want %v: the group is the split's, not the command's", got.Argv, want)
	}

	// An explicit -- ends the shelf's own flags, so a command word may be
	// --group itself.
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "--", "--group"}); err != nil {
			t.Fatalf("dm dev --shelf -- --group: %v", err)
		}
	})
	if got.Group != "" {
		t.Fatalf("an escaped --group sent group %q, want the default group", got.Group)
	}

	// A flag with no value is refused before any split.
	if err := Run([]string{"dev", "--shelf", "--group"}); err == nil || !strings.Contains(err.Error(), "needs a value") {
		t.Fatalf("dm dev --shelf --group = %v, want the value refusal", err)
	}
}

// TestDevShelfWithoutTheFlagKeepsTheDefaultGroup proves an absent --group means
// no group: the split carries the empty name, the default group the shelf
// paints as its own rows.
func TestDevShelfWithoutTheFlagKeepsTheDefaultGroup(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	var got wire.Msg
	startFakeServer(t, "main", func(_ net.Conn, req wire.Msg) (wire.Msg, bool) {
		got = req
		return wire.Msg{OK: true, Res: json.RawMessage(`{"pane":"w1p9"}`)}, true
	})
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "sleep", "1"}); err != nil {
			t.Fatalf("dm dev --shelf: %v", err)
		}
	})
	if got.Group != "" {
		t.Fatalf("dm dev --shelf without --group sent group %q, want the default group", got.Group)
	}
}

// TestDevPaneNameTruncatesOnARuneBoundary proves a long command reaches the
// server inside the name cap: the cut lands between runes, so the name stays
// valid UTF-8 and the split is never refused for a command that runs.
func TestDevPaneNameTruncatesOnARuneBoundary(t *testing.T) {
	args := make([]string, 50)
	for i := range args {
		args[i] = "\u20ac"
	}
	got := devPaneName("/b/dm.worktrees/dev-view-w1", args)
	if len(got) > maxDevPaneName {
		t.Fatalf("name is %d bytes, cap is %d", len(got), maxDevPaneName)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("name %q is not valid UTF-8: the cut split a rune", got)
	}
	if !strings.HasPrefix(got, "dev-view-w1: ") {
		t.Fatalf("name %q does not lead with the folder", got)
	}
}

// TestDevPaneNameLeavesNoTrailingColon proves a name cut just after the folder's
// colon drops it, so the label reads as a folder, not as a command that lost its
// text.
func TestDevPaneNameLeavesNoTrailingColon(t *testing.T) {
	got := devPaneName("/"+strings.Repeat("a", maxDevPaneName-1), nil)
	if len(got) > maxDevPaneName {
		t.Fatalf("name is %d bytes, cap is %d", len(got), maxDevPaneName)
	}
	if strings.HasSuffix(got, ":") {
		t.Fatalf("name %q ends with the folder's colon", got)
	}
	if got != strings.Repeat("a", maxDevPaneName-1) {
		t.Fatalf("name = %q, want the folder alone", got)
	}
}

// TestDevFleetOncePrintsTheRegistry proves the dispatch reaches the view with
// --once and that it prints one plain frame: the run's command and repo, and
// the preview line the missing session leaves beside the rows.
func TestDevFleetOncePrintsTheRegistry(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("DM_SESSION", "main")
	dir := dev.DirAt(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(dev.Record{PID: 4242, Repo: "/r/proj", Command: "go run .", Pane: "w1p9"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "4242.json"), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	// No server answers, so the preview read fails. The rows are the view's
	// answer and they still print; the error stands beside them.
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "fleet", "--once"}); err != nil {
			t.Fatalf("dm dev fleet --once: %v", err)
		}
	})
	for _, want := range []string{"dm dev fleet", "go run .", "proj", "4242", "pane w1p9"} {
		if !strings.Contains(out, want) {
			t.Errorf("dm dev fleet --once does not carry %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "PREVIEW pane w1p9") {
		t.Errorf("dm dev fleet --once does not head the preview with the pane:\n%s", out)
	}
	if !strings.Contains(out, "! ") {
		t.Errorf("dm dev fleet --once does not print the preview's error beside the rows:\n%s", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("the one-shot frame carries escapes:\n%q", out)
	}
}

// TestDevFleetHelpCarriesItsRowFlags proves the fleet row is its help: -h lists
// the flags the view reads, with the row's summaries.
func TestDevFleetHelpCarriesItsRowFlags(t *testing.T) {
	text := usageOf(t, parseVerb(t, "dev fleet"))
	for _, want := range []string{"--interval D", "how often to re-read the registry", "--once", "print one frame and exit"} {
		if !strings.Contains(text, want) {
			t.Errorf("dm dev fleet -h does not carry %q:\n%s", want, text)
		}
	}
}

// TestDevFleetRefusesASurplusArgument proves an argument its row does not take
// is refused, the way every other verb refuses one.
func TestDevFleetRefusesASurplusArgument(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	t.Setenv("DM_SESSION", "main")
	err := Run([]string{"dev", "fleet", "--once", "extra"})
	if err == nil || !strings.Contains(err.Error(), `unexpected argument "extra"`) {
		t.Fatalf("dm dev fleet --once extra = %v, want the surplus refusal", err)
	}
}

// TestDevFleetWithNoTerminalPrintsOneFrame proves a pipe gets one frame and the
// verb exits, the way dm plan fleet does: the loop needs a terminal.
func TestDevFleetWithNoTerminalPrintsOneFrame(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	t.Setenv("DM_SESSION", "main")
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "fleet", "--interval", "5s"}); err != nil {
			t.Fatalf("dm dev fleet --interval: %v", err)
		}
	})
	if !strings.Contains(out, "dm dev fleet") {
		t.Fatalf("dm dev fleet --interval printed no frame:\n%s", out)
	}
}

// writeDevDecl writes one .dm/dev.kdl under dir, the way a repo commits its
// declaration.
func writeDevDecl(t *testing.T, dir, src string) {
	t.Helper()
	dm := filepath.Join(dir, ".dm")
	if err := os.MkdirAll(dm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dm, "dev.kdl"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// devRepo is a directory holding one declaration, which the verbs read from the
// tests' working directory.
func devRepo(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	writeDevDecl(t, dir, src)
	return dir
}

// holdRecord creates a live record under root and returns its lock. The cleanup
// releases the lock and removes the file, so the registry stays clean.
func holdRecord(t *testing.T, root, name string, rec dev.Record) *dev.Lock {
	t.Helper()
	lk, err := dev.Create(root, name, rec)
	if err != nil {
		t.Fatalf("create a live record: %v", err)
	}
	t.Cleanup(func() {
		_ = lk.Release()
		_ = dev.Remove(root, name)
	})
	return lk
}

// TestDevUpChoosesTheTask proves the choice rule: the argument, then
// default-task, then the task called dev, then a refusal listing the file's
// tasks.
func TestDevUpChoosesTheTask(t *testing.T) {
	decl := devenv.File{
		Default: "api",
		Tasks: []devenv.Task{
			{Name: "dev"},
			{Name: "api"},
			{Name: "worker"},
		},
	}
	tests := []struct {
		name string
		file devenv.File
		arg  string
		want string
		err  string
	}{
		{name: "the argument wins", file: decl, arg: "worker", want: "worker"},
		{name: "default-task next", file: decl, want: "api"},
		{
			name: "a task called dev next",
			file: devenv.File{Tasks: []devenv.Task{{Name: "web"}, {Name: "dev"}}},
			want: "dev",
		},
		{
			name: "no default and no dev refuses with the list",
			file: devenv.File{Tasks: []devenv.Task{{Name: "web"}, {Name: "api"}}},
			err:  `"web", "api"`,
		},
		{
			name: "an unknown name refuses with the list",
			file: decl,
			arg:  "nope",
			err:  `no task "nope"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := devTaskChoice(tt.file, tt.arg)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("devTaskChoice = %v, want an error carrying %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("devTaskChoice: %v", err)
			}
			if got.Name != tt.want {
				t.Fatalf("devTaskChoice = %q, want %q", got.Name, tt.want)
			}
		})
	}
}

// TestDevUpRefusesTheDuplicateRun proves one live run per task per worktree: the
// second up is refused by name, before a pane is asked for.
func TestDevUpRefusesTheDuplicateRun(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := devRepo(t, "task \"dev\" {\n    cmd \"sleep 30\"\n}\n")
	t.Chdir(dir)
	holdRecord(t, root, dev.RecordName(os.Getpid()), dev.Record{
		PID: os.Getpid(), Task: "dev", Pane: "w1p7", Command: "sleep 30", Started: time.Now().UTC(),
	})
	err := Run([]string{"dev", "up", "dev"})
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("dm dev up on a live run = %v, want the duplicate refusal", err)
	}
	if !strings.Contains(err.Error(), "w1p7") {
		t.Fatalf("the refusal does not name the pane: %v", err)
	}
}

// TestDevUpRefusesAPortAHeldRunHolds proves a live run in another worktree that
// holds the ready port stops the start: the up names the worktree and the pane,
// and never ends the run.
func TestDevUpRefusesAPortAHeldRunHolds(t *testing.T) {
	if _, known := dev.Ports(os.Getpid()); !known {
		t.Skip("this platform cannot read listening sockets")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := devRepo(t, "task \"web\" {\n    cmd \"sleep 30\"\n    ready { port "+strconv.Itoa(port)+" }\n}\n")
	t.Chdir(dir)
	holdRecord(t, root, "4242.json", dev.Record{
		PID: os.Getpid(), Worktree: "/other/wt", Task: "web", Pane: "w9p1", Started: time.Now().UTC(),
	})
	err = Run([]string{"dev", "up", "web"})
	if err == nil || !strings.Contains(err.Error(), "is held by") {
		t.Fatalf("dm dev up on a held port = %v, want the port refusal", err)
	}
	for _, want := range []string{"w9p1", "/other/wt"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the port refusal does not name %q: %v", want, err)
		}
	}
	// The run was not touched: its record still holds its lock.
	entries, err := dev.List(root)
	if err != nil || len(entries) != 1 || !entries[0].Live {
		t.Fatalf("the refused up ended the foreign run: %v %+v", err, entries)
	}
}

// TestDevUpRefusesARawPortHolder proves a port no run registered is still
// refused, and named by its pid: dm never kills a process it did not start.
func TestDevUpRefusesARawPortHolder(t *testing.T) {
	if _, known := dev.Ports(os.Getpid()); !known {
		t.Skip("this platform cannot read listening sockets")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	t.Setenv("DM_STATE", t.TempDir())
	dir := devRepo(t, "task \"web\" {\n    cmd \"sleep 30\"\n    ready { port "+strconv.Itoa(port)+" }\n}\n")
	t.Chdir(dir)
	err = Run([]string{"dev", "up", "web"})
	if err == nil || !strings.Contains(err.Error(), "pid "+strconv.Itoa(os.Getpid())) {
		t.Fatalf("dm dev up on a raw port holder = %v, want the pid named", err)
	}
}

// TestDevUpSendsOneShelfSplit proves the start is the shelf split dev --shelf
// sends, with the task's directory and the task in the pane's argv, and that
// --no-wait answers with the pane id at once.
func TestDevUpSendsOneShelfSplit(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	var got wire.Msg
	startFakeServer(t, "main", func(_ net.Conn, req wire.Msg) (wire.Msg, bool) {
		got = req
		return wire.Msg{OK: true, Res: json.RawMessage(`{"pane":"w1p9"}`)}, true
	})
	dir := devRepo(t, "task \"dev\" {\n    cmd \"npm run dev\"\n    cwd \".\"\n}\n")
	t.Chdir(dir)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "up", "dev", "--no-wait"}); err != nil {
			t.Fatalf("dm dev up --no-wait: %v", err)
		}
	})
	if strings.TrimSpace(out) != "w1p9" {
		t.Fatalf("dm dev up --no-wait printed %q, want the pane id alone", out)
	}
	if got.Action != "split" || got.Target != "w1p2" || !got.Shelf || !got.NoFocus {
		t.Fatalf("dm dev up sent %+v, want a shelf split of the caller's pane", got)
	}
	if want := filepath.Join(dir, "."); filepath.Clean(got.Cwd) != filepath.Clean(want) {
		t.Fatalf("dm dev up sent cwd %q, want the task's directory %q", got.Cwd, want)
	}
	if got.Name != "dev: npm run dev" {
		t.Fatalf("dm dev up sent name %q, want the task and its command", got.Name)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "dev", "--task", "dev", "sh", "-c", "npm run dev"}
	if strings.Join(got.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", got.Argv, want)
	}
}

// TestDevUpTimesOut leaves the run alive proves the readiness budget ends the
// wait with exit 1 and the pane still printed: a slow start is not a stopped
// run.
func TestDevUpTimesOut(t *testing.T) {
	// A port nobody listens on: the budget, not the probe, ends the wait.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	startFakeServer(t, "main", okHandler(`{"pane":"w1p8"}`))
	dir := devRepo(t, "task \"dev\" {\n    cmd \"sleep 30\"\n    timeout \"300ms\"\n    ready { port "+strconv.Itoa(port)+" }\n}\n")
	t.Chdir(dir)
	var runErr error
	out := testutil.CaptureStdout(t, func() {
		runErr = Run([]string{"dev", "up", "dev"})
	})
	if runErr == nil || !strings.Contains(runErr.Error(), "not ready after 300ms") {
		t.Fatalf("dm dev up on a slow task = %v, want the timeout refusal", runErr)
	}
	if !strings.Contains(runErr.Error(), "still up") {
		t.Errorf("the timeout does not say the run is still up: %v", runErr)
	}
	if strings.TrimSpace(out) != "w1p8" {
		t.Fatalf("dm dev up on a timeout printed %q, want the pane id", out)
	}
}

// TestDevTasksListsTheDeclaration proves tasks reads the file from the working
// directory and joins it with this worktree's live run.
func TestDevTasksListsTheDeclaration(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	dir := devRepo(t, `default-task "dev"
task "dev" {
    cmd "npm run dev"
}
task "api" {
    cmd "go run ./cmd/api"
    ready { delay "2s" }
    stop { signal "INT" }
}
`)
	t.Chdir(dir)
	holdRecord(t, root, dev.RecordName(os.Getpid()), dev.Record{
		PID: os.Getpid(), Task: "dev", Pane: "w1p3", Command: "sh -c npm run dev", Started: time.Now().UTC(),
	})
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "tasks", "--json"}); err != nil {
			t.Fatalf("dm dev tasks --json: %v", err)
		}
	})
	var rows []struct {
		Task  string `json:"task"`
		Cmd   string `json:"cmd"`
		Cwd   string `json:"cwd"`
		Live  bool   `json:"live"`
		State string `json:"state"`
		Pane  string `json:"pane"`
		Ready struct {
			Kind  string `json:"kind"`
			Delay string `json:"delay"`
		} `json:"ready"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("dm dev tasks --json printed %q: %v", out, err)
	}
	if len(rows) != 2 {
		t.Fatalf("dm dev tasks listed %d tasks, want 2: %s", len(rows), out)
	}
	if rows[0].Task != "dev" || rows[0].Cmd != "npm run dev" || !rows[0].Live || rows[0].Pane != "w1p3" {
		t.Fatalf("the dev row = %+v, want the live run's pane", rows[0])
	}
	if rows[0].State != "running" {
		t.Errorf("a task ready when its pane starts reads %q, want running", rows[0].State)
	}
	if rows[1].Task != "api" || rows[1].Live {
		t.Fatalf("the api row = %+v, want no live run", rows[1])
	}
	if rows[1].Ready.Kind != "delay" || rows[1].Ready.Delay != "2s" {
		t.Errorf("the api readiness = %+v, want the declared delay", rows[1].Ready)
	}
	table := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "tasks"}); err != nil {
			t.Fatalf("dm dev tasks: %v", err)
		}
	})
	for _, want := range []string{"TASK", "STATE", "READY", "PANE", "PORTS", "CMD", "npm run dev", "delay 2s", "w1p3"} {
		if !strings.Contains(table, want) {
			t.Errorf("dm dev tasks does not carry %q:\n%s", want, table)
		}
	}
}

// TestDevTasksNamesTheFile proves a repo with no declaration is an error naming
// .dm/dev.kdl, not an empty table.
func TestDevTasksNamesTheFile(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	t.Chdir(t.TempDir())
	err := Run([]string{"dev", "tasks"})
	if err == nil || !strings.Contains(err.Error(), ".dm/dev.kdl") {
		t.Fatalf("dm dev tasks with no declaration = %v, want the file named", err)
	}
}

// TestDevTaskFlagWritesTheTask proves the pane's own form reaches the record:
// the task name arrives through the command line, never an environment entry.
func TestDevTaskFlagWritesTheTask(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	done := make(chan error, 1)
	go func() { done <- Run([]string{"dev", "--task", "web", "sh", "-c", "sleep 1"}) }()
	deadline := time.Now().Add(10 * time.Second)
	var seen dev.Record
	for time.Now().Before(deadline) && seen.Task == "" {
		entries, err := dev.List(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Live {
				seen = e.Record
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if seen.Task != "web" {
		t.Fatalf("the record task = %q, want web", seen.Task)
	}
	if seen.Command != "sh -c sleep 1" {
		t.Fatalf("the record command = %q, want the command line", seen.Command)
	}
	if err := <-done; err != nil {
		t.Fatalf("dm dev --task web: %v", err)
	}
}

// TestDevTaskFlagNeedsACommand proves the pane's form refuses a task and no
// command: a pane that runs nothing is not a run.
func TestDevTaskFlagNeedsACommand(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	err := Run([]string{"dev", "--task", "web"})
	if err == nil || !strings.Contains(err.Error(), "needs a task name and a command") {
		t.Fatalf("dm dev --task web = %v, want the refusal", err)
	}
}

// gitRun runs one git command in dir and returns its output, skipping the test
// when git is not there.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testutil.GitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestDevDownMatchesTheWorktree proves down stops this worktree's run and only
// that run: a second live run of the same task in a linked worktree keeps
// running, and the stopped one's record is freed.
func TestDevDownMatchesTheWorktree(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	wt := filepath.Join(parent, "wt")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "init", "-q", "-b", "main")
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "one")
	gitRun(t, repo, "worktree", "add", "-q", wt)
	repoTop := strings.TrimSpace(gitRun(t, repo, "rev-parse", "--show-toplevel"))
	wtTop := strings.TrimSpace(gitRun(t, wt, "rev-parse", "--show-toplevel"))

	writeDevDecl(t, repo, "task \"dev\" {\n    cmd \"sleep 30\"\n    stop { timeout \"100ms\" }\n}\n")
	root := t.TempDir()
	t.Setenv("DM_STATE", root)

	// Two supervisors, one per worktree: each holds its record's lock for its
	// command's life, and releases it when the command ends.
	start := func(worktree string) (*exec.Cmd, string) {
		cmd := exec.Command("sh", "-c", "sleep 30")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		})
		name := dev.RecordName(cmd.Process.Pid)
		lk, err := dev.Create(root, name, dev.Record{
			PID: cmd.Process.Pid, Repo: repoTop, Worktree: worktree,
			Cwd: worktree, Command: "sh -c sleep 30",
			Task: "dev", Started: time.Now().UTC(),
		})
		if err != nil {
			t.Fatalf("create the record: %v", err)
		}
		go func() {
			_ = cmd.Wait()
			_ = lk.Release()
			_ = dev.Remove(root, name)
		}()
		return cmd, name
	}
	ours, _ := start("")
	theirs, theirsName := start(wtTop)

	t.Chdir(repo)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "down", "dev"}); err != nil {
			t.Fatalf("dm dev down: %v", err)
		}
	})
	if !strings.Contains(out, "stopped dev") || !strings.Contains(out, "pid "+strconv.Itoa(ours.Process.Pid)) {
		t.Fatalf("dm dev down printed %q, want this worktree's run named", out)
	}
	// The other worktree's run is untouched: its record is still live.
	entries, err := dev.List(root)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == theirsName && e.Live {
			found = true
		}
	}
	if !found {
		t.Fatalf("dm dev down touched the other worktree's record: %+v", entries)
	}
	if err := theirs.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("dm dev down ended the other worktree's run: %v", err)
	}
}

// TestDevDownWithoutARun proves down on a task with no live run says so and
// exits 0: stopping nothing is not a failure.
func TestDevDownWithoutARun(t *testing.T) {
	t.Setenv("DM_STATE", t.TempDir())
	dir := devRepo(t, "task \"dev\" {\n    cmd \"sleep 30\"\n}\n")
	t.Chdir(dir)
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "down"}); err != nil {
			t.Fatalf("dm dev down with no run: %v", err)
		}
	})
	if !strings.Contains(out, "is not running in this worktree") {
		t.Fatalf("dm dev down printed %q, want the one line", out)
	}
}

// TestDevLsShowsTheTask proves a record's task reaches both ls forms beside the
// run it belongs to.
func TestDevLsShowsTheTask(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DM_STATE", root)
	holdRecord(t, root, "5151.json", dev.Record{
		PID: 5151, Task: "web", Command: "sh -c npm run dev", Started: time.Now().UTC(),
	})
	out := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "ls"}); err != nil {
			t.Fatalf("dm dev ls: %v", err)
		}
	})
	if !strings.Contains(out, "TASK") || !strings.Contains(out, "web") {
		t.Fatalf("dm dev ls does not show the task:\n%s", out)
	}
	raw := testutil.CaptureStdout(t, func() {
		if err := Run([]string{"dev", "ls", "--json"}); err != nil {
			t.Fatalf("dm dev ls --json: %v", err)
		}
	})
	if !strings.Contains(raw, `"task":"web"`) {
		t.Fatalf("dm dev ls --json does not carry the task: %s", raw)
	}
}

// TestDevShelfCarriesTheOwner proves --owner rides the split as the pane's
// owner mark, that the flag is not passed to the command, that it parses before
// or after --group, and that an absent flag sends nothing.
func TestDevShelfCarriesTheOwner(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	t.Setenv("DM_PANE", "w1p2")
	var got wire.Msg
	startFakeServer(t, "main", func(_ net.Conn, req wire.Msg) (wire.Msg, bool) {
		got = req
		return wire.Msg{OK: true, Res: json.RawMessage(`{"pane":"w1p9"}`)}, true
	})

	// --owner on its own.
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "--owner", "sin/w1", "sleep", "1"}); err != nil {
			t.Fatalf("dm dev --shelf --owner: %v", err)
		}
	})
	if got.Action != "split" || !got.Shelf || got.Owner != "sin/w1" {
		t.Fatalf("dm dev --shelf --owner sent %+v, want a shelf split owned by sin/w1", got)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{exe, "dev", "sleep", "1"}
	if strings.Join(got.Argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v, want %v: the owner is the split's, not the command's", got.Argv, want)
	}

	// The two flags parse in either order.
	for _, order := range [][]string{
		{"--owner", "sin/w1", "--group", "sin"},
		{"--group", "sin", "--owner", "sin/w1"},
	} {
		args := append([]string{"dev", "--shelf"}, order...)
		args = append(args, "sleep", "1")
		captureStdout(t, func() {
			if err := Run(args); err != nil {
				t.Fatalf("dm %s: %v", strings.Join(args, " "), err)
			}
		})
		if got.Owner != "sin/w1" || got.Group != "sin" {
			t.Fatalf("dm %v sent owner %q group %q, want both set", order, got.Owner, got.Group)
		}
	}

	// An absent flag sends no mark: the split carries the empty field.
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "sleep", "1"}); err != nil {
			t.Fatalf("dm dev --shelf: %v", err)
		}
	})
	if got.Owner != "" {
		t.Fatalf("dm dev --shelf without --owner sent owner %q, want none", got.Owner)
	}

	// A flag with no value is refused before any split, and an escaped one is a
	// command word.
	if err := Run([]string{"dev", "--shelf", "--owner"}); err == nil || !strings.Contains(err.Error(), "needs a value") {
		t.Fatalf("dm dev --shelf --owner = %v, want the value refusal", err)
	}
	captureStdout(t, func() {
		if err := Run([]string{"dev", "--shelf", "--", "--owner"}); err != nil {
			t.Fatalf("dm dev --shelf -- --owner: %v", err)
		}
	})
	if got.Owner != "" {
		t.Fatalf("an escaped --owner sent owner %q, want none", got.Owner)
	}
}
