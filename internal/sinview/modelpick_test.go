package sinview

// The model picker's tests: the command, the catalog read, the keys a list
// owns, and the switch. They drive the model's keys and the apply path and read
// the frame as a grid, so no test reaches the network and none reads the real
// cache.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/tui"
)

// modelFixture is a catalog of three, one of them a model the catalog names no
// window for.
func modelFixture() []sin.ModelEntry {
	return []sin.ModelEntry{
		{ID: "anthropic/claude-x", Name: "Anthropic: Claude X", ContextLength: 200000},
		{ID: "deepseek/deepseek-v4", Name: "DeepSeek V4", ContextLength: 64000},
		{ID: "openai/gpt-4o", Name: "OpenAI: GPT-4o", ContextLength: 128000},
		{ID: "moonshot/kimi", Name: "Kimi", ContextLength: 0},
	}
}

// modelStub is a loop that carries the model surface and the key. It records
// the id it was set to, and every catalog fetch it was asked for.
type modelStub struct {
	model   string
	sets    []string
	key     string
	fetches int
	models  []sin.ModelEntry
	err     error
}

func (s *modelStub) TurnTyped(context.Context, string, string, []string) error { return nil }

func (s *modelStub) Model() string { return s.model }

func (s *modelStub) SetModel(id string) { s.model = id; s.sets = append(s.sets, id) }

func (s *modelStub) Key() string { return s.key }

func (s *modelStub) fetch(context.Context) ([]sin.ModelEntry, error) {
	s.fetches++
	return s.models, s.err
}

// keylessLoop carries the model surface and no key at all: it is the one-shot
// loop's shape, and the view must refuse it rather than wait on a request it
// cannot make.
type keylessLoop struct{ stub *modelStub }

func (k keylessLoop) TurnTyped(context.Context, string, string, []string) error { return nil }

func (k keylessLoop) Model() string { return k.stub.model }

func (k keylessLoop) SetModel(id string) { k.stub.SetModel(id) }

// modelPicker builds a model over one log with a catalog stub attached. The
// cache path is under the test's own directory, so no test reads or writes the
// real cache.
func modelPicker(t *testing.T) (*model, *modelStub) {
	t.Helper()
	log := fakeLog(t, "main", userRecord("earlier"), assistantRecord("ok"))
	m := modelFor(t, log, 80, 24)
	stub := &modelStub{model: "anthropic/claude-x", key: "k", models: modelFixture()}
	m.agent = stub
	m.catalogPath = filepath.Join(t.TempDir(), "sin", "models.json")
	m.catalog = stub.fetch
	return m, stub
}

// readModel runs the read the command asked for and hands its answer back the
// way the loop does.
func readModel(t *testing.T, m *model, cmds []tui.Cmd) {
	t.Helper()
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("the command asked for %d commands, want one read", len(cmds))
	}
	m.apply(cmds[0].Read())
}

// openModelList is /model and its answer: the list is open on the fixture.
func openModelList(t *testing.T, m *model) *modelStub {
	t.Helper()
	stub, _ := m.agent.(*modelStub)
	readModel(t, m, m.command("/model"))
	if !m.modelOpen {
		t.Fatalf("/model opened no list: %q", m.notice)
	}
	return stub
}

// TestModelCommandTakesNoArgument pins the table row: the command is named
// once, with a hint, and with no argument, so the list's own open rule works
// and a space would make the line an argument line instead.
func TestModelCommandTakesNoArgument(t *testing.T) {
	entry, ok := lookupCommand("/model")
	if !ok {
		t.Fatal("/model is not in the command table")
	}
	if entry.Arg {
		t.Error("/model takes an argument, so the list never opens on its name")
	}
	if entry.Hint == "" {
		t.Error("/model has no hint for the list")
	}
	// The existing rows keep their hints, so a new command does not quietly
	// rename the one next to it.
	for _, want := range []struct{ name, hint string }{
		{"/session", "switch to a session, or list them"},
		{"/fold", "fold the conversation into a summary"},
		{"/route", "show the hosts this model could route to"},
	} {
		got, ok := lookupCommand(want.name)
		if !ok || got.Hint != want.hint {
			t.Errorf("%s reads %q, want %q", want.name, got.Hint, want.hint)
		}
	}
}

// TestModelCommandNeedsTheModelSurface pins the gate: a loop that cannot switch
// a model says so instead of opening a list it could not act on.
func TestModelCommandNeedsTheModelSurface(t *testing.T) {
	log := fakeLog(t, "main")
	m := modelFor(t, log, 80, 24)
	m.agent = plainLoop{}
	m.catalogPath = filepath.Join(t.TempDir(), "models.json")
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a loop with no model surface asked for %d commands", len(cmds))
	}
	if !m.noticeErr || m.notice != "this session cannot switch models" {
		t.Fatalf("notice = %q err=%v, want the refusal", m.notice, m.noticeErr)
	}
	if m.modelOpen || len(m.models) != 0 {
		t.Fatal("a refused command opened a list")
	}

	// No loop at all is the other refusal, and it reads differently.
	m.agent = nil
	m.command("/model")
	if !m.noticeErr || m.notice != "no session open" {
		t.Fatalf("notice = %q err=%v, want the empty-session refusal", m.notice, m.noticeErr)
	}
}

// TestModelCommandReadsTheCatalogOnce pins the fetch: one read, every row of the
// fixture in catalog order, the notice cleared, and the list open.
func TestModelCommandReadsTheCatalogOnce(t *testing.T) {
	m, stub := modelPicker(t)
	cmds := m.command("/model")
	if stub.fetches != 0 {
		t.Fatalf("the command fetched %d times on the key path", stub.fetches)
	}
	if !strings.Contains(m.notice, "reading the catalog") {
		t.Fatalf("notice = %q, want the read named", m.notice)
	}
	readModel(t, m, cmds)
	if stub.fetches != 1 {
		t.Fatalf("the read fetched %d times, want one", stub.fetches)
	}
	if !m.modelOpen {
		t.Fatalf("the answer opened no list: %q", m.notice)
	}
	if m.notice != "" || m.noticeErr {
		t.Errorf("the open list left the notice %q err=%v, want it cleared", m.notice, m.noticeErr)
	}
	rows := m.modelMatches()
	if len(rows) != len(modelFixture()) {
		t.Fatalf("the list holds %d rows, want the catalog's %d", len(rows), len(modelFixture()))
	}
	for i, at := range rows {
		if at != i {
			t.Errorf("row %d points at catalog %d, want the catalog order", i, at)
		}
		if got, want := modelName(m.models[at]), modelName(modelFixture()[i]); got != want {
			t.Errorf("row %d is %q, want %q", i, got, want)
		}
	}
	if m.modelSel != 0 {
		t.Errorf("the selection is %d, want the first row", m.modelSel)
	}
}

// TestModelSecondOpenCostsNoFetch pins the rows on the model: a second /model
// after a successful open asks the loop for nothing, even with the cache
// removed, because the rows are already here.
func TestModelSecondOpenCostsNoFetch(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	m.key(tui.Key{Name: "esc"})
	if m.modelOpen {
		t.Fatal("esc left the list open")
	}
	// A path with no cache and a fetcher that fails, so only the held rows can
	// answer this open.
	m.catalogPath = filepath.Join(t.TempDir(), "nothing", "models.json")
	stub.err = errors.New("the catalog must not be fetched again")
	before := stub.fetches
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a second /model asked for %d commands, want the held rows", len(cmds))
	}
	if stub.fetches != before {
		t.Fatalf("a second /model fetched %d times", stub.fetches-before)
	}
	if !m.modelOpen {
		t.Fatal("a second /model opened no list")
	}
	if got := len(m.modelMatches()); got != len(modelFixture()) {
		t.Fatalf("a second /model holds %d rows, want %d", got, len(modelFixture()))
	}
}

// TestModelFailedFetchIsOneNotice pins the failure: one error notice naming it,
// and no list, because a catalog nobody could fetch is not a choice.
func TestModelFailedFetchIsOneNotice(t *testing.T) {
	m, stub := modelPicker(t)
	stub.err = errors.New("openrouter 401: no key")
	readModel(t, m, m.command("/model"))
	if m.modelOpen || len(m.models) != 0 {
		t.Fatal("a failed fetch opened a list")
	}
	if !m.noticeErr {
		t.Fatalf("a failed fetch is not an error notice: %q", m.notice)
	}
	if !strings.Contains(m.notice, "openrouter 401: no key") {
		t.Fatalf("notice = %q, want the failure named", m.notice)
	}
}

// TestModelWithoutAKeyIsRefused pins the keyless loop: it says so and spends no
// fetch, rather than waiting on a request it cannot make.
func TestModelWithoutAKeyIsRefused(t *testing.T) {
	m, stub := modelPicker(t)
	m.agent = keylessLoop{stub: stub}
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a keyless loop asked for %d commands", len(cmds))
	}
	if stub.fetches != 0 {
		t.Fatalf("a keyless loop fetched %d times", stub.fetches)
	}
	if m.modelOpen {
		t.Fatal("a keyless loop opened a list")
	}
	if !m.noticeErr || !strings.Contains(m.notice, "no key") {
		t.Fatalf("notice = %q err=%v, want the key named", m.notice, m.noticeErr)
	}
}

// TestModelListNarrowsThroughTheFilter pins the query: the empty line lists the
// catalog in order, and a query ranks the one obvious match first.
func TestModelListNarrowsThroughTheFilter(t *testing.T) {
	m, _ := modelPicker(t)
	openModelList(t, m)
	typeLine(m, "gpt")
	rows := m.modelMatches()
	if len(rows) == 0 {
		t.Fatal("gpt kept no rows")
	}
	best := m.models[rows[0]]
	if best.ID != "openai/gpt-4o" {
		t.Fatalf("gpt ranked %q first, want openai/gpt-4o", best.ID)
	}
	// The row is the row the frame paints, not only the filter's answer.
	found := false
	for _, line := range bodyLines(m) {
		content := contentOf(m, line)
		if strings.HasPrefix(content, strings.Repeat(" ", pickerInset)+"OpenAI: GPT-4o") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the narrowed list does not paint the row:\n%s", m.view())
	}
	if m.modelSelOf(rows) != 0 {
		t.Errorf("the narrowed list selected %d, want the first row", m.modelSelOf(rows))
	}
}

// TestModelListClampsAndEscLeavesTheModelAlone pins the two ends of the list
// and the close: up at the first row and down at the last stay put, and esc
// closes the list without touching the loop.
func TestModelListClampsAndEscLeavesTheModelAlone(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	rows := m.modelMatches()
	m.key(tui.Key{Name: "up"})
	if m.modelSel != 0 {
		t.Fatalf("up past the first row landed on %d", m.modelSel)
	}
	for i := 1; i < len(rows); i++ {
		m.key(tui.Key{Name: "down"})
		if m.modelSel != i {
			t.Fatalf("down landed on %d, want %d", m.modelSel, i)
		}
	}
	m.key(tui.Key{Name: "down"})
	if m.modelSel != len(rows)-1 {
		t.Fatalf("down past the last row landed on %d, want %d", m.modelSel, len(rows)-1)
	}
	m.key(tui.Key{Name: "esc"})
	if m.modelOpen || len(m.prompt) != 0 {
		t.Fatalf("esc left the list open on %q", string(m.prompt))
	}
	if len(stub.sets) != 0 {
		t.Fatalf("esc switched the model to %v", stub.sets)
	}
	if m.modelID != "test/model" {
		t.Errorf("esc moved the frame's model to %q", m.modelID)
	}
	if len(m.models) != len(modelFixture()) {
		t.Errorf("esc dropped the rows: %d left", len(m.models))
	}
}

// TestModelEnterSwitchesTheSession pins the switch: the loop is told the id,
// the frame's model and window follow the catalog's row, and the notice names
// the model the header now paints.
func TestModelEnterSwitchesTheSession(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	m.key(tui.Key{Name: "down"})
	m.key(tui.Key{Name: "down"})
	if got := m.models[m.modelMatches()[m.modelSel]].ID; got != "openai/gpt-4o" {
		t.Fatalf("the selection sits on %q, want openai/gpt-4o", got)
	}
	m.key(tui.Key{Name: "enter"})
	if len(stub.sets) != 1 || stub.sets[0] != "openai/gpt-4o" {
		t.Fatalf("the loop was set to %v, want openai/gpt-4o once", stub.sets)
	}
	if m.modelID != "openai/gpt-4o" {
		t.Errorf("the frame's model is %q, want openai/gpt-4o", m.modelID)
	}
	if m.window != 128000 {
		t.Errorf("the window is %d, want the catalog's 128000", m.window)
	}
	if m.modelOpen {
		t.Error("the switch left the list open")
	}
	if want := "model " + shortModel("openai/gpt-4o"); m.notice != want {
		t.Errorf("notice = %q, want %q", m.notice, want)
	}
	if strings.Contains(m.notice, "/") {
		t.Errorf("notice = %q, want the short name the header prints", m.notice)
	}
	// The header repaints with the new short name.
	if got := plainRow(m.headerRow(m.layoutOf())); !strings.Contains(got, shortModel("openai/gpt-4o")) {
		t.Errorf("the header reads %q, want the new model", got)
	}
}

// TestModelWithNoWindowStillSwitches pins the honest zero: a model the catalog
// names no window for switches, and the meter then measures nothing.
func TestModelWithNoWindowStillSwitches(t *testing.T) {
	m, stub := modelPicker(t)
	m.window = 128000
	openModelList(t, m)
	typeLine(m, "kimi")
	rows := m.modelMatches()
	if len(rows) == 0 || m.models[rows[0]].ID != "moonshot/kimi" {
		t.Fatalf("kimi kept %v, want the one row", rows)
	}
	m.key(tui.Key{Name: "enter"})
	if len(stub.sets) != 1 || stub.sets[0] != "moonshot/kimi" {
		t.Fatalf("the loop was set to %v, want moonshot/kimi once", stub.sets)
	}
	if m.modelID != "moonshot/kimi" {
		t.Errorf("the frame's model is %q, want moonshot/kimi", m.modelID)
	}
	if m.window != 0 {
		t.Errorf("the window is %d, want the catalog's zero", m.window)
	}
}

// TestModelRefusesWhileATurnRuns pins the gate: the model belongs to the
// session and not to the turn, so a running turn refuses and nothing moves.
func TestModelRefusesWhileATurnRuns(t *testing.T) {
	m, stub := modelPicker(t)
	m.busy = true
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("/model while busy asked for %d commands", len(cmds))
	}
	if stub.fetches != 0 {
		t.Fatalf("/model while busy fetched %d times", stub.fetches)
	}
	if m.modelOpen || len(m.models) != 0 {
		t.Fatal("/model while busy opened a list")
	}
	if !m.noticeErr || m.notice != "busy: finish or esc first" {
		t.Fatalf("notice = %q err=%v, want the busy refusal", m.notice, m.noticeErr)
	}
	if len(stub.sets) != 0 || m.modelID != "test/model" {
		t.Errorf("/model while busy moved the model: %v, frame %q", stub.sets, m.modelID)
	}
}

// TestModelDoesNotOpenOverTheSessionPicker pins one list at a time: the session
// picker owns the frame, so /model refuses rather than opening a second list.
func TestModelDoesNotOpenOverTheSessionPicker(t *testing.T) {
	m, stub := modelPicker(t)
	m.state = t.TempDir()
	m.command("/session")
	if !m.resumeOpen {
		t.Fatalf("/session did not open the picker: %q", m.notice)
	}
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("/model over the session picker asked for %d commands", len(cmds))
	}
	if m.modelOpen {
		t.Fatal("/session then /model opened both lists")
	}
	if stub.fetches != 0 {
		t.Fatalf("/model over the session picker fetched %d times", stub.fetches)
	}
	// A key is the session picker's while it is open, and the model list's keys
	// never reach it.
	m.key(tui.Key{Name: "down"})
	if m.modelOpen {
		t.Fatal("a list key opened the model picker over the session picker")
	}
}

// TestModelRowsFitThePane proves the width rule at two sizes: every frame row is
// the pane, the list's rows included, and the conversation above the list still
// paints.
func TestModelRowsFitThePane(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m, _ := modelPicker(t)
		m.cols, m.rows = cols, 24
		openModelList(t, m)
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Errorf("%d cols: frame row %d is %d cells", cols, y, got)
			}
		}
		for i, line := range strings.Split(strings.TrimSuffix(m.view(), "\n"), "\n") {
			if got := cells.Cells(line); got != cols {
				t.Errorf("%d cols: view row %d is %d cells: %q", cols, i, got, line)
			}
		}
		// The transcript keeps the rows above the block, so the list never
		// covers what the operator just read.
		l := m.layoutOf()
		body := bodyLines(m)
		top := len(body) - (len(modelFixture()) + 2)
		if top < 1 {
			t.Fatalf("%d cols: the body has no room above the block: %d rows", cols, len(body))
		}
		if got, want := strings.TrimRight(contentOf(m, body[top-1]), " "), transcriptTail(t, m); got != want {
			t.Errorf("%d cols: the row above the block is %q, want the transcript's tail %q", cols, got, want)
		}
		grid := testutilGrid(t, m)
		cell := grid.Cell(l.margin+pickerInset, l.bodyTop+top+1)
		if !sameRGB(cell.Style.Bg, th.Palette.RailFocusBG) {
			t.Errorf("%d cols: the selected row's ground is %+v, want the focus ground", cols, cell.Style.Bg)
		}
		if want := []rune(modelName(modelFixture()[0]))[0]; cell.Content != string(want) {
			t.Errorf("%d cols: the selected row starts with %q, want %q", cols, cell.Content, string(want))
		}
	}
}

// TestModelRowCarriesTheIDAndTheWindow pins the hint: the id the switch sends,
// the context window and the current mark, so a row says what it will do.
func TestModelRowCarriesTheIDAndTheWindow(t *testing.T) {
	m, _ := modelPicker(t)
	m.modelID = "deepseek/deepseek-v4"
	openModelList(t, m)
	lines := make([]string, 0, len(m.models))
	for _, line := range bodyLines(m) {
		lines = append(lines, strings.TrimRight(contentOf(m, line), " "))
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Anthropic: Claude X",
		"anthropic/claude-x",
		"200k",
		"DeepSeek V4",
		"deepseek/deepseek-v4",
		"64k",
		"current",
		"128k",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("the list is missing %q:\n%s", want, joined)
		}
	}
	// The current mark sits on the session's model and no other row.
	for _, line := range lines {
		if strings.Contains(line, "current") && !strings.Contains(line, "deepseek/deepseek-v4") {
			t.Errorf("the current mark is on the wrong row: %q", line)
		}
	}
	// A row with no window names none, rather than a zero.
	for _, line := range lines {
		if strings.Contains(line, "moonshot/kimi") && strings.Contains(line, " ctx") {
			t.Errorf("a model with no window printed one: %q", line)
		}
	}
}

// TestModelNoMatchRow pins the empty case: a query the catalog does not keep
// paints one dim row inside the same block.
func TestModelNoMatchRow(t *testing.T) {
	m, _ := modelPicker(t)
	openModelList(t, m)
	typeLine(m, "zzz")
	if got := len(m.modelMatches()); got != 0 {
		t.Fatalf("zzz kept %d rows, want none", got)
	}
	body := bodyLines(m)
	top := len(body) - 3
	if got := strings.TrimSpace(contentOf(m, body[top+1])); got != "no model matches" {
		t.Fatalf("the no-match row is %q, want the notice", got)
	}
	if m.modelSelOf(nil) != 0 {
		t.Errorf("the empty list selected %d, want the first row", m.modelSelOf(nil))
	}
}

// TestModelPickerOpensByEnter pins the door the operator uses: the line
// /model runs the command through the picker it opens, and the answer opens the
// list, so a command with no argument is reached by typing and enter.
func TestModelPickerOpensByEnter(t *testing.T) {
	m, stub := modelPicker(t)
	cmds := func() []tui.Cmd {
		typeLine(m, "/model")
		if !m.pickerOpen() {
			t.Fatalf("/model closed the command picker")
		}
		return m.key(tui.Key{Name: "enter"})
	}()
	readModel(t, m, cmds)
	if !m.modelOpen {
		t.Fatalf("the typed command opened no list: %q", m.notice)
	}
	if stub.fetches != 1 {
		t.Fatalf("the typed command fetched %d times, want one", stub.fetches)
	}
}

// TestModelHintOfAnEmptyEntry pins the row's two halves: a catalog row with no
// window carries the id alone, and a row with no name falls back to its id,
// because a row with no text matches nothing.
func TestModelHintOfAnEmptyEntry(t *testing.T) {
	for _, e := range []sin.ModelEntry{
		{ID: "plain/id"},
		{ID: "plain/id", ContextLength: 0},
	} {
		if got := modelHint(e, ""); got != "plain/id" {
			t.Errorf("modelHint(%+v) = %q, want the id alone", e, got)
		}
		if got := modelName(e); got != "plain/id" {
			t.Errorf("modelName(%+v) = %q, want the id", e, got)
		}
	}
	e := sin.ModelEntry{ID: "a/b", Name: "B", ContextLength: 1_000_000}
	if got, want := modelHint(e, "a/b"), "a/b  1M  current"; got != want {
		t.Errorf("modelHint = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(modelName(sin.ModelEntry{Name: "only a name", ID: "x/y"})), "only a name"; got != want {
		t.Errorf("modelName = %q, want %q", got, want)
	}
}

// TestModelSwitchRepaintsTheMeter pins the frame after the switch: the bill is
// measured against the new window, so a stale cache would keep the old model's
// numbers under the new name.
func TestModelSwitchRepaintsTheMeter(t *testing.T) {
	log := fakeLog(t, "main",
		userRecord("measure it"),
		assistantRecord("ok"),
		sin.Record{Kind: "usage", Usage: &sin.Usage{PromptTokens: 64000, Cost: 0.002}},
	)
	m := modelFor(t, log, 100, 30)
	m.modelID = "anthropic/claude-x"
	m.window = 200000
	if meter := m.meter(); !strings.Contains(meter, "32% of 200k") {
		t.Fatalf("the meter reads %q before the switch, want the first model's share", meter)
	}
	stub := &modelStub{model: "anthropic/claude-x", key: "k", models: modelFixture()}
	m.agent = stub
	m.catalogPath = filepath.Join(t.TempDir(), "sin", "models.json")
	m.catalog = stub.fetch
	openModelList(t, m)
	typeLine(m, "deepseek")
	m.key(tui.Key{Name: "enter"})
	if m.window != 64000 {
		t.Fatalf("the window is %d, want 64000", m.window)
	}
	if meter := m.meter(); !strings.Contains(meter, "100% of 64k") {
		t.Fatalf("the meter reads %q after the switch, want the new model's share", meter)
	}
}
