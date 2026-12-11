package sinview

// The model picker's tests: the command, the catalog read, the keys a list
// owns, and the switch. They drive the model's keys and the apply path and read
// the frame as a grid, so no test reaches the network and none reads the real
// cache.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
// the id it was set to, and every catalog fetch it was asked for. The model is
// behind a lock because a turn goroutine reads it while the key path writes it,
// which is the shape the real loop has.
type modelStub struct {
	mu      sync.Mutex
	model   string
	sets    []string
	key     string
	fetches int
	models  []sin.ModelEntry
	err     error
}

func (s *modelStub) TurnTyped(context.Context, string, string, []string) error { return nil }

func (s *modelStub) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *modelStub) SetModel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.model = id
	s.sets = append(s.sets, id)
}

// setRecords is what the loop was switched to, for a test that reads it after
// the fact.
func (s *modelStub) setRecords() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sets...)
}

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

func (k keylessLoop) Model() string { return k.stub.Model() }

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
	if selIn(rows, m.modelSel) != 0 {
		t.Errorf("the narrowed list selected %d, want the first row", selIn(rows, m.modelSel))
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
	if len(stub.setRecords()) != 0 {
		t.Fatalf("esc switched the model to %v", stub.setRecords())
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
	if len(stub.setRecords()) != 1 || stub.setRecords()[0] != "openai/gpt-4o" {
		t.Fatalf("the loop was set to %v, want openai/gpt-4o once", stub.setRecords())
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
	if len(stub.setRecords()) != 1 || stub.setRecords()[0] != "moonshot/kimi" {
		t.Fatalf("the loop was set to %v, want moonshot/kimi once", stub.setRecords())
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
	if len(stub.setRecords()) != 0 || m.modelID != "test/model" {
		t.Errorf("/model while busy moved the model: %v, frame %q", stub.setRecords(), m.modelID)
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
	if selIn(nil, m.modelSel) != 0 {
		t.Errorf("the empty list selected %d, want the first row", selIn(nil, m.modelSel))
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

// TestModelEnterRefusedMidTurn pins the shared gate from the picker's side:
// enter while a turn runs refuses with the same notice the typed command gives,
// and nothing is switched. The typed door and the picker's enter ask one
// function, so a fix in one cannot leave the other open.
func TestModelEnterRefusedMidTurn(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	// A turn starts under the open list, the way a steer or a follow-up would.
	m.busy = true
	m.key(tui.Key{Name: "enter"})
	if got := stub.setRecords(); len(got) != 0 {
		t.Fatalf("enter mid-turn switched the model to %v", got)
	}
	if !m.noticeErr || m.notice != "busy: finish or esc first" {
		t.Fatalf("notice = %q err=%v, want the busy refusal", m.notice, m.noticeErr)
	}
	if m.modelID != "test/model" || m.window != 0 {
		t.Errorf("enter mid-turn moved the frame to %q window %d", m.modelID, m.window)
	}
	// The gate is the typed command's too, so both doors read one sentence.
	m.notice = ""
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("the typed command asked for %d commands mid-turn", len(cmds))
	}
	if m.notice != "busy: finish or esc first" {
		t.Fatalf("the typed door reads %q, want the same refusal", m.notice)
	}
}

// TestModelCatalogHeldWhileATurnRuns pins the answer that lands mid-turn: the
// rows are kept, the notice names the next /model, and no list opens, so enter
// is never offered a choice it would have to refuse. The rows are not lost:
// the next /model opens them with no second fetch.
func TestModelCatalogHeldWhileATurnRuns(t *testing.T) {
	m, stub := modelPicker(t)
	cmds := m.command("/model")
	if len(cmds) != 1 || cmds[0].Read == nil {
		t.Fatalf("want one read, got %d", len(cmds))
	}
	m.busy = true
	m.apply(cmds[0].Read())
	if m.modelOpen {
		t.Fatal("the catalog opened a list under a running turn")
	}
	if len(m.models) != len(modelFixture()) {
		t.Fatalf("the held rows are %d, want the catalog's %d", len(m.models), len(modelFixture()))
	}
	if !m.noticeErr || !strings.Contains(m.notice, "held") {
		t.Fatalf("notice = %q err=%v, want the rows held and the next /model named", m.notice, m.noticeErr)
	}
	// The turn ends, and the next /model opens the held rows for free.
	m.busy = false
	before := stub.fetches
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("the second /model asked for %d commands, want the held rows", len(cmds))
	}
	if stub.fetches != before {
		t.Fatalf("the second /model fetched again: %d", stub.fetches-before)
	}
	if !m.modelOpen {
		t.Fatal("the held rows opened no list")
	}
}

// TestSessionOpenedReadsTheLoopsModel pins the one seam every open door runs: a
// pick, then /new, and the header names the model the new loop actually calls.
// The window follows the same id, resolved without a request.
func TestSessionOpenedReadsTheLoopsModel(t *testing.T) {
	m, _ := modelPicker(t)
	dir := t.TempDir()
	m.state = dir
	// The next loop is built from the config's model, which is the shape a real
	// open has: it knows nothing about the pick.
	next := &modelStub{model: "test/model", key: "k"}
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: next}, nil
	}
	openModelList(t, m)
	typeLine(m, "deepseek")
	m.key(tui.Key{Name: "enter"})
	if m.modelID != "deepseek/deepseek-v4" || m.window != 64000 {
		t.Fatalf("the pick left %q window %d", m.modelID, m.window)
	}
	m.newSession("fresh")
	if m.modelID != next.Model() {
		t.Fatalf("the header names %q but the loop calls %q", m.modelID, next.Model())
	}
	if m.window != 0 {
		t.Errorf("the window is %d, want the flat default for a model the catalog does not name", m.window)
	}
	// The header and the switch agree, which is the whole claim.
	if got := plainRow(m.headerRow(m.layoutOf())); !strings.Contains(got, shortModel(next.Model())) {
		t.Errorf("the header reads %q, want %q", got, shortModel(next.Model()))
	}
	if m.log != nil {
		_ = m.log.Close()
	}
}

// TestSwitchSessionKeepsACatalogWindow pins the other half of the seam: a model
// the held rows name keeps its window after the switch, because the rows are
// the session's and the model is the same one.
func TestSwitchSessionKeepsACatalogWindow(t *testing.T) {
	m, _ := modelPicker(t)
	dir := t.TempDir()
	writeLog(t, dir, "work", userRecord("from work"))
	m.state = dir
	next := &modelStub{model: "openai/gpt-4o", key: "k"}
	m.open = func(id string) (opened, error) {
		log, err := sin.OpenSession(dir, id)
		if err != nil {
			return opened{}, err
		}
		return opened{log: log, agent: next}, nil
	}
	openModelList(t, m)
	m.switchSession("work")
	if m.modelID != "openai/gpt-4o" {
		t.Fatalf("the header names %q, want the loop's model", m.modelID)
	}
	// The window comes from the cache at the path this model reads, never from
	// the operator's own cache: the test writes the one it expects there.
	if m.window != 128000 {
		t.Fatalf("the window is %d, want the held row's 128000", m.window)
	}
	if m.log != nil {
		_ = m.log.Close()
	}
}

// TestModelListOwnsEveryKey pins the block: while the list is open, no key
// starts a turn, queues a line, runs a command or opens another list. The two
// keys that used to leak are alt+enter and a typed /session line.
func TestModelListOwnsEveryKey(t *testing.T) {
	for _, name := range []string{"alt+enter", "enter", "pgup", "home", "tab"} {
		m, stub := modelPicker(t)
		m.state = t.TempDir()
		openModelList(t, m)
		m.notice = ""
		cmds := m.key(tui.Key{Name: name})
		if name == "enter" {
			// Enter is the list's own key: it switches and stays in the list's
			// business, and it never starts a turn.
			if m.busy {
				t.Errorf("enter in the list started a turn")
			}
			continue
		}
		if len(cmds) != 0 {
			t.Errorf("%s in the model list asked for %d commands", name, len(cmds))
		}
		if m.busy {
			t.Errorf("%s in the model list started a turn", name)
		}
		if m.resumeOpen {
			t.Errorf("%s in the model list opened the session picker", name)
		}
		if len(stub.setRecords()) != 0 {
			t.Errorf("%s in the model list switched the model", name)
		}
	}

	// ctrl+c is the quit key above every list, which is not one of the four
	// things a list must not pass on: it starts no turn and opens nothing.
	m, _ := modelPicker(t)
	openModelList(t, m)
	cmds := m.key(tui.Key{Name: "ctrl+c"})
	if len(cmds) != 1 || !cmds[0].Quit {
		t.Fatalf("ctrl+c in the model list asked for %v, want quit", cmds)
	}

	// A typed command line in the list is its filter, not a dispatch.
	line, _ := modelPicker(t)
	line.state = t.TempDir()
	openModelList(t, line)
	line.setInput("/session", len("/session"))
	if cmds := line.key(tui.Key{Name: "alt+enter"}); len(cmds) != 0 {
		t.Fatalf("alt+enter on a command line asked for %d commands", len(cmds))
	}
	if line.resumeOpen {
		t.Fatal("a command line in the model list opened the session picker")
	}
	if !line.modelOpen {
		t.Fatal("a command line in the model list closed it")
	}
	if got := string(line.prompt); got != "/session" {
		t.Errorf("the filter reads %q, want the line kept as the filter", got)
	}
}

// TestSessionPickerOwnsEveryKey pins the same block on the other list, so the
// fix reaches both doors: alt+enter under the session picker starts nothing.
func TestSessionPickerOwnsEveryKey(t *testing.T) {
	m, stub := modelPicker(t)
	m.state = t.TempDir()
	m.command("/session")
	if !m.resumeOpen {
		t.Fatalf("/session opened no picker: %q", m.notice)
	}
	typeLine(m, "/model")
	if cmds := m.key(tui.Key{Name: "alt+enter"}); len(cmds) != 0 {
		t.Fatalf("alt+enter under the session picker asked for %d commands", len(cmds))
	}
	if m.busy || len(stub.setRecords()) != 0 {
		t.Errorf("alt+enter under the session picker acted: busy=%v sets=%v", m.busy, stub.setRecords())
	}
	if !m.resumeOpen {
		t.Error("alt+enter closed the session picker")
	}
}

// TestListsRefuseOverAPanel pins the shared panel gate: neither list opens over
// a panel, and the refusal names the panel. One helper, so the hole cannot be
// closed in one door and left open in the other.
func TestListsRefuseOverAPanel(t *testing.T) {
	m, stub := modelPicker(t)
	m.panel = []string{"route"}
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("/model over a panel asked for %d commands", len(cmds))
	}
	if m.modelOpen || stub.fetches != 0 {
		t.Fatalf("/model over a panel opened a list or fetched: open=%v fetches=%d", m.modelOpen, stub.fetches)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "panel") {
		t.Fatalf("notice = %q err=%v, want the panel named", m.notice, m.noticeErr)
	}

	m.state = t.TempDir()
	m.command("/session")
	if m.resumeOpen {
		t.Fatal("/session over a panel opened the picker")
	}
	if !m.noticeErr || !strings.Contains(m.notice, "panel") {
		t.Fatalf("notice = %q err=%v, want the panel named", m.notice, m.noticeErr)
	}
	if m.panel == nil {
		t.Error("the refusal closed the panel")
	}
}

// TestSelectionClampIsOneRule pins the shared clamp: one helper, the same
// answer for every list, and an empty list has no selection.
func TestSelectionClampIsOneRule(t *testing.T) {
	rows := []int{4, 1, 7}
	for _, sel := range []int{-3, 0, 1, 2, 9} {
		want := min(max(sel, 0), len(rows)-1)
		if got := selIn(rows, sel); got != want {
			t.Errorf("selIn(%v) = %d, want %d", sel, got, want)
		}
	}
	if got := selIn(nil, 5); got != 0 {
		t.Errorf("selIn on an empty list = %d, want 0", got)
	}
	// The command picker keeps its own rule on top: no rows means no selection.
	m := newModel("main")
	m.pick, m.pickQuery = 3, "x"
	m.setInput("/zzz", 4)
	if got := m.pickerSel(nil); got != -1 {
		t.Errorf("the command picker on no rows selected %d, want -1", got)
	}
}

// TestModelLineTypedDuringTheReadComesBack pins the read's answer against a
// line already in the field: the line is held, the filter starts empty, and
// closing the list puts the line back. Words nobody repeats never vanish.
func TestModelLineTypedDuringTheReadComesBack(t *testing.T) {
	m, _ := modelPicker(t)
	cmds := m.command("/model")
	typeLine(m, "a thought")
	m.apply(cmds[0].Read())
	if !m.modelOpen {
		t.Fatalf("the answer opened no list: %q", m.notice)
	}
	if got := string(m.prompt); got != "" {
		t.Fatalf("the filter reads %q, want it empty", got)
	}
	if got := len(m.modelMatches()); got != len(modelFixture()) {
		t.Fatalf("the empty filter keeps %d rows, want the catalog's %d", got, len(modelFixture()))
	}
	m.key(tui.Key{Name: "esc"})
	if got := string(m.prompt); got != "a thought" {
		t.Fatalf("the closed list left the line %q, want the held line back", got)
	}
}

// TestModelEnterWithNoRowsSaysSo pins the empty filter: enter names the escape
// instead of doing nothing, and the list stays open so esc is still one key
// away.
func TestModelEnterWithNoRowsSaysSo(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	m.setInput("zzzz", 4)
	if rows := m.modelMatches(); len(rows) != 0 {
		t.Fatalf("zzzz kept %d rows, want none", len(rows))
	}
	m.notice = ""
	m.key(tui.Key{Name: "enter"})
	if !strings.Contains(m.notice, "esc") {
		t.Fatalf("enter on no rows reads %q, want the escape named", m.notice)
	}
	if !m.modelOpen {
		t.Error("enter on no rows closed the list without switching")
	}
	if len(stub.setRecords()) != 0 {
		t.Errorf("enter on no rows switched the model to %v", stub.setRecords())
	}
}

// TestModelWindowFallsBackToTheCache pins the honest window after a session
// switch: a model the held rows do not name is resolved from the catalog cache
// at this session's path, with no request.
func TestModelWindowFallsBackToTheCache(t *testing.T) {
	m, _ := modelPicker(t)
	// The list opens first, so the fetch answers rather than the cache this test
	// then writes at the same path.
	openModelList(t, m)
	if err := os.MkdirAll(filepath.Dir(m.catalogPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.catalogPath, []byte(`[{"id":"other/model","name":"Other","context_length":32000}]`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.windowFor("other/model"); got != 32000 {
		t.Fatalf("windowFor = %d, want the cache's 32000", got)
	}
	if got := m.windowFor("nobody/knows"); got != 0 {
		t.Fatalf("windowFor for an unknown model = %d, want zero", got)
	}
	// The held rows answer first, so a pick costs no cache read.
	if got := m.windowFor("deepseek/deepseek-v4"); got != 64000 {
		t.Fatalf("windowFor = %d, want the held row's 64000", got)
	}
}

// TestModelKeylessHeldRowsAreRefused pins the nicer door: a session that holds
// rows from an earlier open and has no key is refused by the one gate, on the
// typed command and on enter alike. The notice keeps its sentence.
func TestModelKeylessHeldRowsAreRefused(t *testing.T) {
	m, stub := modelPicker(t)
	// The rows are already the session's, the shape a switch to a keyless loop
	// leaves behind.
	openModelList(t, m)
	m.key(tui.Key{Name: "esc"})
	if len(m.models) != len(modelFixture()) {
		t.Fatalf("the list holds %d rows, want the catalog's", len(m.models))
	}
	m.agent = keylessLoop{stub: stub}
	m.notice = ""
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("a keyless session holding rows asked for %d commands", len(cmds))
	}
	if m.modelOpen {
		t.Fatal("a keyless session holding rows opened the list")
	}
	if want := "this session has no key: the model catalog needs one"; m.notice != want || !m.noticeErr {
		t.Fatalf("notice = %q err=%v, want %q", m.notice, m.noticeErr, want)
	}
	// The rows are still there, so a session that gets its key back opens them.
	if got := len(m.models); got != len(modelFixture()) {
		t.Errorf("the refused open dropped the rows: %d left", got)
	}
}

// TestModelRacingReadsKeepTheHeldMessage pins the two-read race: the second
// answer lands on an open list, so it replaces the rows and leaves the hold the
// first open took. The composed message comes back, not the filter typed since.
func TestModelRacingReadsKeepTheHeldMessage(t *testing.T) {
	m, stub := modelPicker(t)
	// Two /model lines, so two reads are out at once.
	first := m.command("/model")
	second := m.command("/model")
	if len(first) != 1 || first[0].Read == nil || len(second) != 1 || second[0].Read == nil {
		t.Fatalf("want two reads, got %d and %d", len(first), len(second))
	}
	// The operator composes a message while both reads are out.
	m.setInput("my message", len("my message"))
	m.apply(first[0].Read())
	if !m.modelOpen {
		t.Fatalf("the first answer opened no list: %q", m.notice)
	}
	typeLine(m, "gpt")
	m.apply(second[0].Read())
	if got := len(m.models); got != len(modelFixture()) {
		t.Fatalf("the second answer holds %d rows, want the catalog's %d", got, len(modelFixture()))
	}
	if !m.modelOpen {
		t.Fatal("the second answer closed the list")
	}
	m.key(tui.Key{Name: "esc"})
	if got := string(m.prompt); got != "my message" {
		t.Fatalf("the closed list left %q, want the composed message back", got)
	}
	if got := stub.setRecords(); len(got) != 0 {
		t.Errorf("esc switched the model to %v", got)
	}
}

// TestModelCatalogAnswerLeavesEarlierRowsAlone pins the gate order: an answer
// landing mid-turn assigns nothing over rows an earlier open holds, and the
// notice still says the rows are held, because they are.
func TestModelCatalogAnswerLeavesEarlierRowsAlone(t *testing.T) {
	m, stub := modelPicker(t)
	openModelList(t, m)
	m.key(tui.Key{Name: "esc"})
	held := append([]sin.ModelEntry(nil), m.models...)

	// A second read answers with a shorter catalog while a turn runs. The read
	// was in flight before the turn started, which is the shape the race has.
	smaller := []sin.ModelEntry{{ID: "one/only", Name: "Only"}}
	stub.models = smaller
	m.busy = true
	m.apply(modelCatalog{models: smaller})
	if m.modelOpen {
		t.Fatal("the mid-turn answer opened a list")
	}
	if len(m.models) != len(held) || m.models[0].ID != held[0].ID {
		t.Fatalf("the mid-turn answer replaced the held rows: %+v", m.models)
	}
	if !m.noticeErr || !strings.Contains(m.notice, "held") {
		t.Fatalf("notice = %q err=%v, want the rows held and named", m.notice, m.noticeErr)
	}

	// A session holding nothing keeps the answer, so a request is never spent
	// for nothing.
	m.busy = false
	m.models = nil
	m.apply(modelCatalog{models: smaller})
	if !m.modelOpen {
		t.Fatalf("the answer opened no list on empty rows: %q", m.notice)
	}
	if len(m.models) != 1 || m.models[0].ID != "one/only" {
		t.Fatalf("the rows are %+v, want the answer kept", m.models)
	}
}

// TestModelPickResetsTheHeldLine pins the other half of the hold: a pick closes
// the list, and the filter that closed it is not promoted to a message.
func TestModelPickResetsTheHeldLine(t *testing.T) {
	m, _ := modelPicker(t)
	openModelList(t, m)
	typeLine(m, "gpt")
	m.key(tui.Key{Name: "enter"})
	if got := string(m.prompt); got != "" {
		t.Fatalf("the pick left the filter on the line: %q", got)
	}
	if m.modelHeld != "" {
		t.Errorf("the pick left a held line: %q", m.modelHeld)
	}
}

// TestModelListClearsImages pins the one frame key a list lets through: ctrl+x
// drops the attachments under either list, because the strip that shows them
// still paints there with its own hint.
func TestModelListClearsImages(t *testing.T) {
	m, _ := modelPicker(t)
	m.images = []string{"/tmp/a.png"}
	openModelList(t, m)
	if !strings.Contains(m.view(), "ctrl+x clears") {
		t.Fatal("the strip paints no clear hint under the list")
	}
	if cmds := m.key(tui.Key{Name: "ctrl+x"}); len(cmds) != 0 {
		t.Fatalf("ctrl+x under the model list asked for %d commands", len(cmds))
	}
	if len(m.images) != 0 {
		t.Fatalf("ctrl+x left %d attachments under the model list", len(m.images))
	}
	if !m.modelOpen {
		t.Error("ctrl+x closed the model list")
	}

	other := newModel("main")
	other.state = t.TempDir()
	other.images = []string{"/tmp/a.png"}
	other.openResume(false)
	other.key(tui.Key{Name: "ctrl+x"})
	if len(other.images) != 0 {
		t.Fatalf("ctrl+x left %d attachments under the session list", len(other.images))
	}
	if !other.resumeOpen {
		t.Error("ctrl+x closed the session list")
	}
}

// TestModelHeldNoticePerReason pins the sentence a refused catalog answer
// carries, one case per reason the gate can give. A reason the operator can end
// keeps the promise that the next /model opens the rows already read; a reason
// no /model can mend says only what is wrong. The rows are kept either way,
// because a fetch already spent is never thrown away.
func TestModelHeldNoticePerReason(t *testing.T) {
	const promise = "; the catalog is held, /model again"
	cases := []struct {
		name      string
		reason    string
		clearable bool
		set       func(m *model, stub *modelStub)
	}{
		{
			name:      "a turn in flight",
			reason:    "busy: finish or esc first",
			clearable: true,
			set:       func(m *model, _ *modelStub) { m.busy = true },
		},
		{
			name:      "a panel",
			reason:    "a panel is open: any key closes it",
			clearable: true,
			set:       func(m *model, _ *modelStub) { m.panel = []string{"route"} },
		},
		{
			name:      "the session list",
			reason:    "the session list is open: esc first",
			clearable: true,
			set:       func(m *model, _ *modelStub) { m.resumeOpen = true },
		},
		{
			name:   "no session",
			reason: "no session open",
			set:    func(m *model, _ *modelStub) { m.agent = nil },
		},
		{
			name:   "no model surface",
			reason: "this session cannot switch models",
			set:    func(m *model, _ *modelStub) { m.agent = plainLoop{} },
		},
		{
			name:   "no key",
			reason: "this session has no key: the model catalog needs one",
			set:    func(m *model, stub *modelStub) { m.agent = keylessLoop{stub: stub} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, stub := modelPicker(t)
			tc.set(m, stub)
			m.notice = ""
			m.apply(modelCatalog{models: modelFixture()})

			want := tc.reason
			if tc.clearable {
				want += promise
			}
			if m.notice != want {
				t.Fatalf("notice = %q, want %q", m.notice, want)
			}
			if !m.noticeErr {
				t.Errorf("the refusal is not an error notice: %q", m.notice)
			}
			if m.modelOpen {
				t.Error("a refused answer opened the list")
			}
			// The rows survive in both kinds of refusal, so no request is spent
			// twice.
			if got := len(m.models); got != len(modelFixture()) {
				t.Errorf("the answer kept %d rows, want the catalog's %d", got, len(modelFixture()))
			}
			// The promise is only made where it can be kept.
			if promised := strings.Contains(m.notice, "/model again"); promised != tc.clearable {
				t.Errorf("the promise is %v, want %v: %q", promised, tc.clearable, m.notice)
			}
		})
	}
}

// TestModelHeldPromiseIsKept pins the other half of a clearable refusal: after
// the operator ends the condition, the promised /model opens the held rows and
// spends no second fetch.
func TestModelHeldPromiseIsKept(t *testing.T) {
	for _, clear := range []struct {
		name  string
		set   func(m *model)
		clear func(m *model)
	}{
		{"a turn in flight", func(m *model) { m.busy = true }, func(m *model) { m.busy = false }},
		{"a panel", func(m *model) { m.panel = []string{"route"} }, func(m *model) { m.panel = nil }},
		{"the session list", func(m *model) { m.resumeOpen = true }, func(m *model) { m.resumeOpen = false }},
	} {
		t.Run(clear.name, func(t *testing.T) {
			m, stub := modelPicker(t)
			clear.set(m)
			m.apply(modelCatalog{models: modelFixture()})
			if !strings.Contains(m.notice, "/model again") {
				t.Fatalf("the refusal made no promise: %q", m.notice)
			}
			clear.clear(m)
			before := stub.fetches
			if cmds := m.command("/model"); len(cmds) != 0 {
				t.Fatalf("the promised /model asked for %d commands, want the held rows", len(cmds))
			}
			if stub.fetches != before {
				t.Fatalf("the promised /model fetched %d times", stub.fetches-before)
			}
			if !m.modelOpen {
				t.Fatalf("the promised /model opened no list: %q", m.notice)
			}
			if got := len(m.modelMatches()); got != len(modelFixture()) {
				t.Errorf("the list holds %d rows, want the catalog's %d", got, len(modelFixture()))
			}
		})
	}
}

// TestModelPermanentRefusalMakesNoPromise pins the finding itself: a session
// with no key that a catalog answer lands on is told only what is wrong, so the
// operator is not sent to a command that cannot deliver.
func TestModelPermanentRefusalMakesNoPromise(t *testing.T) {
	m, stub := modelPicker(t)
	m.agent = keylessLoop{stub: stub}
	m.apply(modelCatalog{models: modelFixture()})
	if !strings.Contains(m.notice, "no key") {
		t.Fatalf("notice = %q, want the key named", m.notice)
	}
	if strings.Contains(m.notice, "held") || strings.Contains(m.notice, "/model again") {
		t.Fatalf("notice = %q, want no promise a keyless session cannot keep", m.notice)
	}
	// Following the notice is honest: the same plain refusal, and the rows stay
	// for a session that gets its key back.
	m.notice = ""
	if cmds := m.command("/model"); len(cmds) != 0 {
		t.Fatalf("the keyless /model asked for %d commands", len(cmds))
	}
	if m.notice != "this session has no key: the model catalog needs one" {
		t.Fatalf("notice = %q, want the plain refusal", m.notice)
	}
	if got := len(m.models); got != len(modelFixture()) {
		t.Errorf("the held rows are %d, want the catalog's %d", got, len(modelFixture()))
	}
}
