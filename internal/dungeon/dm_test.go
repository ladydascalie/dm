package dungeon

import (
	"context"
	"dm/internal/dispatch"
	"dm/internal/fleet"
	"dm/internal/plan"
	"os"
	"strings"
	"testing"
)

// fixedDM starts a peer whose ids this file asserts on. The fleet and the
// actions that make ids are planted, so a test checks the round trip without
// mirroring the fleet fake's counter.
func fixedDM(t *testing.T) (*peer, string) {
	t.Helper()
	p := newPeer(t, "w1:p9abc:working")
	p.touchWorkspace()
	// The fleet carries a pane with no recorded name: the backend must skip it.
	p.on("list-panes", map[string]any{"panes": []map[string]any{
		{"id": "p9abc", "name": "w1", "status": "working"},
		{"id": "pX", "status": "idle"},
	}}, "")
	p.on("pane", map[string]any{"id": "p9abc", "workspace": "s1", "window": "w1"}, "")
	p.on("split", map[string]any{"pane": "pNEW"}, "")
	p.on("new-workspace", map[string]any{"workspace": "sNEW", "window": "wNEW", "pane": "pROOT"}, "")
	p.on("new-window", map[string]any{"window": "w2", "pane": "p3"}, "")
	return p, p.log
}

func callLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func TestDMAgentsReadsNamedPanesOnly(t *testing.T) {
	fixedDM(t)
	d := fleet.New()
	agents, err := d.Agents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 {
		t.Fatalf("agents = %v, want only the named pane", agents)
	}
	a, ok := agents["w1"]
	if !ok || a.Pane != "p9abc" || a.Status != plan.AgentWorking {
		t.Fatalf("agent = %+v", a)
	}
}

func TestDMSplitSendsRatioAndKeepsFocus(t *testing.T) {
	_, log := fixedDM(t)
	d := fleet.New()
	id, err := d.SplitPane(t.Context(), "p9abc", "right", "/src", 0.25)
	if err != nil {
		t.Fatal(err)
	}
	if id != "pNEW" {
		t.Fatalf("id = %q", id)
	}
	line := callLog(t, log)
	for _, want := range []string{`"action":"split"`, `"target":"p9abc"`, `"dir":"right"`, `"cwd":"/src"`, `"ratio":0.25`, `"nofocus":true`} {
		if !strings.Contains(line, want) {
			t.Fatalf("split call missing %s: %s", want, line)
		}
	}
}

func TestDMCreateWorkspaceAndTab(t *testing.T) {
	_, log := fixedDM(t)
	d := fleet.New()
	ws, tab, root, err := d.CreateWorkspace(t.Context(), "enc", "worker", "/src")
	if err != nil {
		t.Fatal(err)
	}
	if ws != "sNEW" || tab != "wNEW" || root != "pROOT" {
		t.Fatalf("ids = %q %q %q", ws, tab, root)
	}
	id, pane, err := d.CreateTab(t.Context(), "sNEW", "reviewer", "/src")
	if err != nil {
		t.Fatal(err)
	}
	if id != "w2" || pane != "p3" {
		t.Fatalf("tab = %q %q", id, pane)
	}
	line := callLog(t, log)
	if !strings.Contains(line, `"action":"new-workspace"`) || !strings.Contains(line, `"action":"new-window"`) {
		t.Fatalf("calls: %s", line)
	}
	if !strings.Contains(line, `"target":"sNEW"`) {
		t.Fatalf("new-window did not name its workspace: %s", line)
	}
}

func TestDMPaneAndRead(t *testing.T) {
	fixedDM(t)
	d := fleet.New()
	p, err := d.Pane(t.Context(), "p9abc")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "p9abc" || p.Tab != "w1" || p.Workspace != "s1" {
		t.Fatalf("pane = %+v", p)
	}
	text, err := d.Read(t.Context(), "p9abc")
	if err != nil || text != "one\ntwo" {
		t.Fatalf("read = %q, %v", text, err)
	}
}

func TestDMStartAgentRecordsNameThenRuns(t *testing.T) {
	_, log := fixedDM(t)
	d := fleet.New()
	launch := fleet.Launch{
		Name: "w1", Harness: "pi", Pane: "p9abc",
		Env:        []string{"DM_ENCOUNTER=enc", "DM_MINION=w1", "DM_UNIT=u1"},
		Role:       "scout",
		Tools:      "read,bash",
		SessionDir: "/tmp/s",
	}
	err := d.StartAgent(t.Context(), launch)
	if err != nil {
		t.Fatal(err)
	}
	line := callLog(t, log)
	nameAt := strings.Index(line, `"action":"set-pane-name"`)
	runAt := strings.Index(line, `"action":"write-to"`)
	if nameAt < 0 || runAt < 0 || nameAt > runAt {
		t.Fatalf("name must be recorded before the run: %s", line)
	}
	want := `exec env 'DM_ENCOUNTER=enc' 'DM_MINION=w1' 'DM_UNIT=u1' 'pi' '--no-skills' '--no-mcp' '--tools' 'read,bash' '--session-dir' '/tmp/s'`
	if !strings.Contains(line, want) {
		t.Fatalf("the lane environment must precede pi: %s", line)
	}
}

// The ready poll is what makes a start mean "the program is up". A pane that
// reports unknown once is not up yet, and the poll must not take that first
// answer for a start.
func TestDMStartAgentWaitsForTheReadyStatus(t *testing.T) {
	p, _ := fixedDM(t)
	p.then("status",
		canned{res: map[string]any{"state": "unknown"}},
		canned{res: map[string]any{"state": "idle"}},
	)
	if err := fleet.New().StartAgent(t.Context(), fleet.Launch{Name: "w1", Pane: "p9abc"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	statuses := 0
	for _, m := range p.requests() {
		if m.Action == "status" {
			statuses++
		}
	}
	if statuses != 2 {
		t.Fatalf("status was read %d times, want the unknown answer followed by idle", statuses)
	}
}

func TestDMPingCommandQuotes(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	d := fleet.New()
	got := d.PingCommand("p9abc", "it's $HOME `x`")
	want := `dm write-to p9abc --msg 'it'\''s $HOME ` + "`x`" + `' --enter -s main`
	if got != want {
		t.Fatalf("ping = %q, want %q", got, want)
	}
}

func TestDMBoxPingQuotes(t *testing.T) {
	t.Setenv("DM_SESSION", "main")
	d := fleet.New()
	got := d.BoxPing("lane/w1", "it's $HOME `x`")
	want := `dm msg post --key lane/w1 --state done --msg 'it'\''s $HOME ` + "`x`" + `' -s main`
	if got != want {
		t.Fatalf("box ping = %q, want %q", got, want)
	}
}

func TestDMSendKeysSendsEachKey(t *testing.T) {
	_, log := fixedDM(t)
	d := fleet.New()
	if err := d.SendKeys(t.Context(), "w1", "a", "\x1b"); err != nil {
		t.Fatal(err)
	}
	line := callLog(t, log)
	if strings.Count(line, `"action":"keys"`) != 2 {
		t.Fatalf("keys calls: %s", line)
	}
}

func TestParseDMState(t *testing.T) {
	for in, want := range map[string]plan.AgentState{
		"working": plan.AgentWorking, "idle": plan.AgentIdle, "blocked": plan.AgentBlocked,
		"done": plan.AgentDone, "error": plan.AgentUnknown, "": plan.AgentUnknown, "?": plan.AgentUnknown,
	} {
		if got := fleet.ParseState(in); got != want {
			t.Fatalf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestDMCloseIsIdempotent(t *testing.T) {
	fixedDM(t)
	d := fleet.New()
	if err := d.ClosePane(t.Context(), "gone1"); err != nil {
		t.Fatalf("closing a gone pane: %v", err)
	}
	if err := d.CloseWorkspace(t.Context(), "gone2"); err != nil {
		t.Fatalf("closing a gone workspace: %v", err)
	}
	if err := d.ClosePane(t.Context(), "p1"); err != nil {
		t.Fatalf("closing a live pane: %v", err)
	}
}

func TestDMWorkspaces(t *testing.T) {
	fixedDM(t)
	d := fleet.New()
	ws := d.Workspaces(context.Background())
	if len(ws) != 1 || ws[0].ID != "s1" || ws[0].Label != "enc" {
		t.Fatalf("workspaces = %+v", ws)
	}
}

func TestDMSetProjectSendsTheAction(t *testing.T) {
	_, log := fixedDM(t)
	d := fleet.New()
	if err := d.SetProject(t.Context(), "sNEW", "gitops"); err != nil {
		t.Fatal(err)
	}
	line := callLog(t, log)
	for _, want := range []string{`"action":"set-project"`, `"target":"sNEW"`, `"name":"gitops"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("set-project call missing %s: %s", want, line)
		}
	}
}

func TestProjectNameDefaultsToTheRepoFolder(t *testing.T) {
	if got := dispatch.ProjectName(plan.Plan{Repo: "/home/b/Code/LootLocker/gitops-cluster"}); got != "gitops-cluster" {
		t.Fatalf("project = %q, want the repo folder name", got)
	}
	if got := dispatch.ProjectName(plan.Plan{Repo: "/home/b/Code/LootLocker/gitops-cluster", Project: "gitops"}); got != "gitops" {
		t.Fatalf("project = %q, want the plan's project", got)
	}
	if got := dispatch.ProjectName(plan.Plan{Repo: "/"}); got != "" {
		t.Fatalf("project = %q, want empty for a root repo", got)
	}
}

// TestUpTagsTheEncounterWorkspace proves a fresh encounter workspace joins the
// plan's project group, so a lane never inherits the project of whatever
// workspace happened to be active.
func TestUpTagsTheEncounterWorkspace(t *testing.T) {
	repo := gitRepo(t)
	_, log := fixedDM(t)
	t.Setenv("FAKE_NO_WS", "1")
	plan := strings.Replace(planFor(repo), "base: main", "base: main\nproject: gitops", 1)
	planPath, _, _ := encounter(t, repo, plan)

	code, stdout, stderr := runCLI("up", "--mux", "dm", "--no-dispatch", "--plan", planPath)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, stderr, stdout)
	}
	calls := callLog(t, log)
	if !strings.Contains(calls, `"action":"new-workspace"`) {
		t.Fatalf("no workspace was created:\n%s", calls)
	}
	if !strings.Contains(calls, `"action":"set-project"`) ||
		!strings.Contains(calls, `"target":"sNEW"`) ||
		!strings.Contains(calls, `"name":"gitops"`) {
		t.Fatalf("the encounter workspace was not tagged:\n%s", calls)
	}
}

// F14: the reap notice goes under the lane's box key, which is the prefix a
// parent watches, not under the agent name.
func TestDMMarkReadyToReapPostsUnderTheLaneKey(t *testing.T) {
	_, log := fixedDM(t)
	if err := fleet.New().MarkReadyToReap(t.Context(), dispatch.LaneBoxKey("enc", "w1")); err != nil {
		t.Fatal(err)
	}
	line := callLog(t, log)
	if !strings.Contains(line, `"action":"msg-post"`) {
		t.Fatalf("call %q is not a msg-post", line)
	}
	if !strings.Contains(line, `"key":"lane/enc/w1"`) {
		t.Fatalf("msg-post must carry the lane key: %q", line)
	}
}
