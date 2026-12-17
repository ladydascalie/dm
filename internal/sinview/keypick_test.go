package sinview

// The key picker's tests: the command, the list, the keys a list owns, and the
// switch. They drive the model's keys and read the frame as text, so no test
// reads a real sin.kdl and none needs a provider.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"dm/internal/segment"
	"dm/internal/tui"
)

// keyStub is a loop with a keys block. The names are the block's, in file order,
// and the switch records every name it was asked for, the way the real loop's
// does. A mutex guards them because a turn goroutine reads the name while the
// key path writes it, which is the shape the real loop has.
type keyStub struct {
	mu    sync.Mutex
	names []string
	name  string
	sets  []string
	err   error
}

func (s *keyStub) TurnTyped(context.Context, string, string, []string) error { return nil }

func (s *keyStub) KeyName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.name
}

func (s *keyStub) KeyNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.names...)
}

// SetKey is the loop's switch. A name the block does not hold answers with the
// sentence the real loop writes, so the view is proved against the error text it
// will actually carry.
func (s *keyStub) SetKey(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets = append(s.sets, name)
	if s.err != nil {
		return s.err
	}
	found := false
	for _, have := range s.names {
		if have == name {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("no key named %q; keys: %s", name, strings.Join(s.names, ", "))
	}
	s.name = name
	return nil
}

// setRecords is what the loop was asked to switch to, for a test that reads it
// after the fact.
func (s *keyStub) setRecords() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sets...)
}

// keyFixture is a keys block of three names in file order, the session on the
// first.
func keyFixture() []string { return []string{"work", "personal", "team"} }

// keyPicker builds a model over one log with a keyring stub attached.
func keyPicker(t *testing.T) (*model, *keyStub) {
	t.Helper()
	log := fakeLog(t, "main", userRecord("earlier"), assistantRecord("ok"))
	m := modelFor(t, log, 80, 24)
	stub := &keyStub{names: keyFixture(), name: "work"}
	m.agent = stub
	return m, stub
}

// openKeyList is /key, which opens the list on the names in one step: the names
// are the loop's, so there is no read to answer.
func openKeyList(t *testing.T, m *model) {
	t.Helper()
	if cmds := m.command("/key"); len(cmds) != 0 {
		t.Fatalf("/key asked for %d commands, want the names it already has", len(cmds))
	}
	if !m.keyOpen {
		t.Fatalf("/key opened no list: %q", m.notice)
	}
}

// TestKeyCommandIsInTheTable pins the table row: the command is named once,
// with a hint and with an argument allowed, because /key takes a name.
func TestKeyCommandIsInTheTable(t *testing.T) {
	entry, ok := lookupCommand("/key")
	if !ok {
		t.Fatal("/key is not in the command table")
	}
	if entry.Hint != "switch the session's key" {
		t.Errorf("/key's hint reads %q, want the one the plan fixed", entry.Hint)
	}
	if !entry.Arg {
		t.Error("/key takes no argument, so /key personal would not reach the switch")
	}
	// Not Reads: a turn in flight refuses it, so the busy gate must see it as a
	// command that changes what the turn owns.
	if entry.Reads {
		t.Error("/key reads as a read command, so a turn in flight would not refuse it")
	}
	if readsCommand("/key personal") {
		t.Error("readsCommand holds for /key, so a turn in flight runs it")
	}
	// The table stays the one vocabulary: /key is listed, and no alias hides a
	// second name that could collide with /keybindings.
	for alias, canon := range commandAliases {
		if strings.HasPrefix(alias, "/key") || strings.HasPrefix(canon, "/key") {
			t.Errorf("alias %s dispatches %s, which collides with the key commands", alias, canon)
		}
	}
}

// TestKeyOpensTheListInFileOrder pins the empty query: every name the block
// holds, in file order, the first row selected, and the notice cleared.
func TestKeyOpensTheListInFileOrder(t *testing.T) {
	m, _ := keyPicker(t)
	openKeyList(t, m)
	if m.notice != "" || m.noticeErr {
		t.Errorf("the open list left the notice %q err=%v, want it cleared", m.notice, m.noticeErr)
	}
	rows := m.keyMatches()
	if len(rows) != len(keyFixture()) {
		t.Fatalf("the list holds %d rows, want the block's %d", len(rows), len(keyFixture()))
	}
	names := m.keyNames()
	for i, at := range rows {
		if at != i {
			t.Errorf("row %d points at name %d, want the file order", i, at)
		}
		if got, want := names[at], keyFixture()[i]; got != want {
			t.Errorf("row %d is %q, want %q", i, got, want)
		}
	}
	if m.keySel != 0 {
		t.Errorf("the selection is %d, want the first row", m.keySel)
	}
	// The frame paints every name, in the order the block holds them.
	at := -1
	for _, name := range keyFixture() {
		next := strings.Index(pickerRowLine(t, m, name), name)
		if next < at {
			t.Errorf("%s is painted above the name before it", name)
		}
		at = next
	}
}

// TestKeyListNarrowsThroughTheFilter pins the query: typing on the open list
// filters the names, and the obvious match comes first.
func TestKeyListNarrowsThroughTheFilter(t *testing.T) {
	m, _ := keyPicker(t)
	openKeyList(t, m)
	typeLine(m, "pers")
	rows := m.keyMatches()
	if len(rows) == 0 {
		t.Fatal("pers kept no rows")
	}
	if got := m.keyNames()[rows[0]]; got != "personal" {
		t.Fatalf("pers ranked %q first, want personal", got)
	}
	if len(rows) != 1 {
		t.Errorf("pers kept %d rows, want the one it names", len(rows))
	}
	// The row the filter keeps is the row the frame paints.
	if got := strings.TrimRight(pickerRowLine(t, m, "personal"), " "); !strings.Contains(got, "personal") {
		t.Fatalf("the narrowed list paints %q, want personal", got)
	}
	if selIn(rows, m.keySel) != 0 {
		t.Errorf("the narrowed list selected %d, want the first row", selIn(rows, m.keySel))
	}
}

// TestKeyEnterSwitchesTheSession pins the pick: the loop is told the name under
// the selection, the list closes, and the notice names the key the session is
// now on.
func TestKeyEnterSwitchesTheSession(t *testing.T) {
	m, stub := keyPicker(t)
	openKeyList(t, m)
	m.key(tui.Key{Name: "down"})
	if got := m.keyNames()[m.keyMatches()[m.keySel]]; got != "personal" {
		t.Fatalf("the selection sits on %q, want personal", got)
	}
	m.key(tui.Key{Name: "enter"})
	if got := stub.setRecords(); len(got) != 1 || got[0] != "personal" {
		t.Fatalf("the loop was set to %v, want personal once", got)
	}
	if m.keyOpen {
		t.Error("the switch left the list open")
	}
	if got := stub.KeyName(); got != "personal" {
		t.Errorf("the session is on %q, want personal", got)
	}
	if m.notice != "key personal" || m.noticeErr {
		t.Errorf("notice = %q err=%v, want %q", m.notice, m.noticeErr, "key personal")
	}
	if got := string(m.prompt); got != "" {
		t.Errorf("the pick left the filter on the line: %q", got)
	}
}

// TestKeyEscRestoresTheHeldLine pins the close: esc leaves the list without
// touching the loop and puts the line the operator had composed back in the
// field, because the line here was a search and not their message.
func TestKeyEscRestoresTheHeldLine(t *testing.T) {
	m, stub := keyPicker(t)
	m.setInput("a message", len("a message"))
	openKeyList(t, m)
	if got := string(m.prompt); got != "" {
		t.Fatalf("the open list kept the line %q, want the filter empty", got)
	}
	typeLine(m, "wor")
	m.key(tui.Key{Name: "esc"})
	if m.keyOpen {
		t.Fatal("esc left the list open")
	}
	if got := string(m.prompt); got != "a message" {
		t.Fatalf("the closed list left the line %q, want the held message back", got)
	}
	if len(stub.setRecords()) != 0 {
		t.Fatalf("esc switched the key to %v", stub.setRecords())
	}
	if got := stub.KeyName(); got != "work" {
		t.Errorf("esc moved the session's key to %q", got)
	}
}

// TestKeyDirectFormSwitchesWithoutAList pins the typed argument: /key personal
// calls the switch straight, and no list ever opens.
func TestKeyDirectFormSwitchesWithoutAList(t *testing.T) {
	m, stub := keyPicker(t)
	if cmds := m.command("/key personal"); len(cmds) != 0 {
		t.Fatalf("/key personal asked for %d commands", len(cmds))
	}
	if m.keyOpen {
		t.Fatal("/key personal opened a list")
	}
	if got := stub.setRecords(); len(got) != 1 || got[0] != "personal" {
		t.Fatalf("the loop was set to %v, want personal once", got)
	}
	if m.notice != "key personal" || m.noticeErr {
		t.Fatalf("notice = %q err=%v, want the success notice", m.notice, m.noticeErr)
	}
}

// TestKeyUnknownNameIsAnErrorNotice pins the failure: the loop's own error text
// is the notice, the names it lists included, and nothing is charged as a
// switch.
func TestKeyUnknownNameIsAnErrorNotice(t *testing.T) {
	m, stub := keyPicker(t)
	m.command("/key foo")
	if !m.noticeErr {
		t.Fatalf("an unknown name is not an error notice: %q", m.notice)
	}
	if want := `no key named "foo"; keys: work, personal, team`; m.notice != want {
		t.Errorf("notice = %q, want %q", m.notice, want)
	}
	if got := stub.KeyName(); got != "work" {
		t.Errorf("a failed switch moved the session's key to %q", got)
	}
	if m.keyOpen {
		t.Error("a failed switch opened a list")
	}
}

// TestKeyWithNoBlockRefusesAndOpensNothing pins the empty block: no name to
// offer and none to call, so both forms refuse with one notice and the loop is
// never asked to switch.
func TestKeyWithNoBlockRefusesAndOpensNothing(t *testing.T) {
	for _, arg := range []string{"", " work"} {
		m, stub := keyPicker(t)
		stub.names, stub.name = nil, ""
		if cmds := m.command("/key" + arg); len(cmds) != 0 {
			t.Fatalf("/key%s with no block asked for %d commands", arg, len(cmds))
		}
		if m.keyOpen {
			t.Fatalf("/key%s with no block opened a list", arg)
		}
		if want := "no keys block in sin.kdl"; m.notice != want || !m.noticeErr {
			t.Errorf("/key%s reads %q err=%v, want %q", arg, m.notice, m.noticeErr, want)
		}
		if len(stub.setRecords()) != 0 {
			t.Errorf("/key%s with no block called SetKey with %v", arg, stub.setRecords())
		}
	}
}

// TestKeyRefusesWhileATurnRuns pins the gate: the key belongs to the session
// and not to the turn, so a running turn refuses both doors with the sentence
// every other session-changing command gives.
func TestKeyRefusesWhileATurnRuns(t *testing.T) {
	for _, arg := range []string{"", " personal"} {
		m, stub := keyPicker(t)
		m.busy = true
		if cmds := m.command("/key" + arg); len(cmds) != 0 {
			t.Fatalf("/key%s while busy asked for %d commands", arg, len(cmds))
		}
		if m.keyOpen {
			t.Fatalf("/key%s while busy opened a list", arg)
		}
		if want := "busy: finish or esc first"; m.notice != want || !m.noticeErr {
			t.Errorf("/key%s while busy reads %q err=%v, want %q", arg, m.notice, m.noticeErr, want)
		}
		if len(stub.setRecords()) != 0 {
			t.Errorf("/key%s while busy called SetKey with %v", arg, stub.setRecords())
		}
	}
}

// TestKeyEnterRefusedMidTurn pins the same gate from the list's side: enter
// while a turn runs refuses with the typed command's sentence and switches
// nothing, because the two doors ask one function.
func TestKeyEnterRefusedMidTurn(t *testing.T) {
	m, stub := keyPicker(t)
	openKeyList(t, m)
	m.busy = true
	m.key(tui.Key{Name: "enter"})
	if got := stub.setRecords(); len(got) != 0 {
		t.Fatalf("enter mid-turn switched the key to %v", got)
	}
	if want := "busy: finish or esc first"; m.notice != want || !m.noticeErr {
		t.Fatalf("notice = %q err=%v, want %q", m.notice, m.noticeErr, want)
	}
	if !m.keyOpen {
		t.Error("enter mid-turn closed the list without switching")
	}
}

// TestKeyCurrentRowIsHinted pins the row's one mark: the name the session is on
// carries "current" and no other row does.
func TestKeyCurrentRowIsHinted(t *testing.T) {
	m, _ := keyPicker(t)
	openKeyList(t, m)
	joined := make([]string, 0, len(keyFixture()))
	for _, name := range keyFixture() {
		joined = append(joined, strings.TrimRight(pickerRowLine(t, m, name), " "))
	}
	for i, line := range joined {
		want := keyFixture()[i] == "work"
		if got := strings.Contains(line, "current"); got != want {
			t.Errorf("the %q row reads %q, want current=%v", keyFixture()[i], line, want)
		}
	}
	// A switch moves the mark with the session, so the list never says current on
	// the key the turn no longer uses.
	m.key(tui.Key{Name: "esc"})
	m.command("/key team")
	openKeyList(t, m)
	line := strings.TrimRight(pickerRowLine(t, m, "team"), " ")
	if !strings.Contains(line, "current") {
		t.Errorf("after the switch the team row reads %q, want current", line)
	}
	if work := pickerRowLine(t, m, "work"); strings.Contains(work, "current") {
		t.Errorf("after the switch the work row still reads current: %q", work)
	}
}

// TestKeyRowCarriesNoHintButCurrent pins the row's other half: a name that is
// not current carries nothing beside it, so the column holds one fact.
func TestKeyRowCarriesNoHintButCurrent(t *testing.T) {
	m, _ := keyPicker(t)
	if got := m.keyHint("work"); got != "current" {
		t.Errorf("keyHint(work) = %q, want current", got)
	}
	if got := m.keyHint("personal"); got != "" {
		t.Errorf("keyHint(personal) = %q, want nothing", got)
	}
	// A session whose key came from the environment has no name, so no row is
	// marked.
	m.agent.(*keyStub).name = ""
	for _, name := range keyFixture() {
		if got := m.keyHint(name); got != "" {
			t.Errorf("keyHint(%s) with no active name = %q, want nothing", name, got)
		}
	}
}

// TestKeyListOwnsEveryKey pins the block: under an open key list the four list
// keys are the list's and every other key is swallowed, so nothing can start a
// turn, run a command or open a second list.
func TestKeyListOwnsEveryKey(t *testing.T) {
	for _, name := range []string{"alt+enter", "enter", "pgup", "home", "tab"} {
		m, stub := keyPicker(t)
		m.state = t.TempDir()
		openKeyList(t, m)
		m.notice = ""
		cmds := m.key(tui.Key{Name: name})
		if name == "enter" {
			// Enter is the list's own key: it switches and closes, and it never
			// starts a turn.
			if m.busy {
				t.Errorf("enter in the key list started a turn")
			}
			if m.notice != "key work" || m.noticeErr {
				t.Errorf("enter on the current row reads %q err=%v, want the switch notice", m.notice, m.noticeErr)
			}
			continue
		}
		if len(cmds) != 0 {
			t.Errorf("%s in the key list asked for %d commands", name, len(cmds))
		}
		if m.busy {
			t.Errorf("%s in the key list started a turn", name)
		}
		if m.resumeOpen {
			t.Errorf("%s in the key list opened the session picker", name)
		}
		if len(stub.setRecords()) != 0 {
			t.Errorf("%s in the key list switched the key to %v", name, stub.setRecords())
		}
		if !m.keyOpen {
			t.Errorf("%s in the key list closed it", name)
		}
	}

	// A typed command line in the list is its filter, not a dispatch.
	m, _ := keyPicker(t)
	m.state = t.TempDir()
	openKeyList(t, m)
	m.setInput("/session", len("/session"))
	if cmds := m.key(tui.Key{Name: "alt+enter"}); len(cmds) != 0 {
		t.Fatalf("alt+enter on a command line asked for %d commands", len(cmds))
	}
	if m.resumeOpen {
		t.Fatal("a command line in the key list opened the session picker")
	}
	if got := string(m.prompt); got != "/session" {
		t.Errorf("the filter reads %q, want the line kept as the filter", got)
	}
}

// TestKeyListClearsImages pins the one key a list passes on: ctrl+x drops the
// attachments the strip still shows, the way it does under every other list.
func TestKeyListClearsImages(t *testing.T) {
	m, _ := keyPicker(t)
	openKeyList(t, m)
	m.images = []string{"one.png"}
	if cmds := m.key(tui.Key{Name: "ctrl+x"}); len(cmds) != 0 {
		t.Fatalf("ctrl+x in the key list asked for %d commands", len(cmds))
	}
	if len(m.images) != 0 {
		t.Errorf("ctrl+x left %d attachments on the strip", len(m.images))
	}
	if !m.keyOpen {
		t.Error("ctrl+x closed the key list")
	}
}

// TestKeyListsClampAndScroll pins the two ends of the list: up at the first row
// and down at the last stay put.
func TestKeyListsClampAndScroll(t *testing.T) {
	m, _ := keyPicker(t)
	openKeyList(t, m)
	m.key(tui.Key{Name: "up"})
	if m.keySel != 0 {
		t.Fatalf("up past the first row landed on %d", m.keySel)
	}
	for i := 1; i < len(keyFixture()); i++ {
		m.key(tui.Key{Name: "down"})
		if m.keySel != i {
			t.Fatalf("down landed on %d, want %d", m.keySel, i)
		}
	}
	m.key(tui.Key{Name: "down"})
	if m.keySel != len(keyFixture())-1 {
		t.Fatalf("down past the last row landed on %d, want %d", m.keySel, len(keyFixture())-1)
	}
}

// TestKeyEnterWithNoRowsSaysSo pins the empty filter: enter names the escape
// instead of doing nothing, and the list stays open so esc is one key away.
func TestKeyEnterWithNoRowsSaysSo(t *testing.T) {
	m, stub := keyPicker(t)
	openKeyList(t, m)
	m.setInput("zzzz", 4)
	if rows := m.keyMatches(); len(rows) != 0 {
		t.Fatalf("zzzz kept %d rows, want none", len(rows))
	}
	m.notice = ""
	m.key(tui.Key{Name: "enter"})
	if !strings.Contains(m.notice, "esc") || !m.noticeErr {
		t.Fatalf("enter on no rows reads %q err=%v, want the escape named", m.notice, m.noticeErr)
	}
	if !m.keyOpen {
		t.Error("enter on no rows closed the list without switching")
	}
	if len(stub.setRecords()) != 0 {
		t.Errorf("enter on no rows switched the key to %v", stub.setRecords())
	}
	// The empty filter paints one dim row in the same block.
	body := bodyLines(m)
	top := len(body) - 3
	if got := strings.TrimSpace(contentOf(m, body[top+1])); got != "no key matches" {
		t.Fatalf("the no-match row is %q, want the notice", got)
	}
}

// TestKeyNoMatchRowFitsThePane pins the width rule: the list's rows are the pane
// at two sizes, the conversation still paints above the block, and the selected
// row carries the focus ground.
func TestKeyNoMatchRowFitsThePane(t *testing.T) {
	for _, cols := range []int{40, 80} {
		m, _ := keyPicker(t)
		m.cols, m.rows = cols, 24
		openKeyList(t, m)
		for y, r := range m.frame() {
			if got := segment.SegCells(r.segs); got != cols {
				t.Errorf("%d cols: frame row %d is %d cells", cols, y, got)
			}
		}
		l := m.layoutOf()
		body := bodyLines(m)
		top := len(body) - (len(keyFixture()) + 2)
		if top < 1 {
			t.Fatalf("%d cols: the body has no room above the block: %d rows", cols, len(body))
		}
		if got, want := strings.TrimRight(contentOf(m, body[top-1]), " "), transcriptTail(t, m); got != want {
			t.Errorf("%d cols: the row above the block is %q, want the transcript's tail %q", cols, got, want)
		}
		cell := testutilGrid(t, m).Cell(l.margin+pickerInset, l.bodyTop+top+1)
		if !sameRGB(cell.Style.Bg, th.Palette.RailFocusBG) {
			t.Errorf("%d cols: the selected row's ground is %+v, want the focus ground", cols, cell.Style.Bg)
		}
	}
}

// TestKeyDoesNotOpenOverTheSessionPicker pins one list at a time: the session
// picker owns the frame, so /key refuses rather than opening a second list.
func TestKeyDoesNotOpenOverTheSessionPicker(t *testing.T) {
	m, stub := keyPicker(t)
	m.state = t.TempDir()
	m.command("/session")
	if !m.resumeOpen {
		t.Fatalf("/session did not open the picker: %q", m.notice)
	}
	if cmds := m.command("/key"); len(cmds) != 0 {
		t.Fatalf("/key over the session picker asked for %d commands", len(cmds))
	}
	if m.keyOpen {
		t.Fatal("/session then /key opened both lists")
	}
	if len(stub.setRecords()) != 0 {
		t.Fatalf("/key over the session picker switched the key to %v", stub.setRecords())
	}
	if !strings.Contains(m.notice, "session list") {
		t.Errorf("notice = %q, want the session list named", m.notice)
	}
}

// TestKeyDoesNotOpenOverAPanel pins the shared panel gate: no list opens over a
// panel, and the refusal names the panel.
func TestKeyDoesNotOpenOverAPanel(t *testing.T) {
	m, stub := keyPicker(t)
	m.panel = []string{"route"}
	if cmds := m.command("/key"); len(cmds) != 0 {
		t.Fatalf("/key over a panel asked for %d commands", len(cmds))
	}
	if m.keyOpen || len(stub.setRecords()) != 0 {
		t.Fatalf("/key over a panel opened a list or switched: open=%v sets=%v", m.keyOpen, stub.setRecords())
	}
	if !m.noticeErr || !strings.Contains(m.notice, "panel") {
		t.Fatalf("notice = %q err=%v, want the panel named", m.notice, m.noticeErr)
	}
	if m.panel == nil {
		t.Error("the refusal closed the panel")
	}
}

// TestKeySecondOpenKeepsTheTypedFilter pins the stale second open: a /key while
// the list is open keeps the hold the first open took and whatever the operator
// has typed since, because that is the filter now and not their message.
func TestKeySecondOpenKeepsTheTypedFilter(t *testing.T) {
	m, _ := keyPicker(t)
	m.setInput("my message", len("my message"))
	openKeyList(t, m)
	typeLine(m, "pers")
	if cmds := m.command("/key"); len(cmds) != 0 {
		t.Fatalf("a second /key asked for %d commands", len(cmds))
	}
	if !m.keyOpen {
		t.Fatal("a second /key closed the list")
	}
	if got := string(m.prompt); got != "pers" {
		t.Fatalf("the second open left the filter %q, want the typed query kept", got)
	}
	m.key(tui.Key{Name: "esc"})
	if got := string(m.prompt); got != "my message" {
		t.Fatalf("the closed list left %q, want the composed message back", got)
	}
}

// TestKeyCommandNeedsTheKeySurface pins the gate on the loop: a loop that holds
// one unnamed key has nothing to list and nothing to switch, and no loop at all
// reads the same way /model does.
func TestKeyCommandNeedsTheKeySurface(t *testing.T) {
	m, stub := keyPicker(t)
	m.agent = keylessLoop{stub: &modelStub{model: "test/model", key: "k"}}
	if cmds := m.command("/key"); len(cmds) != 0 {
		t.Fatalf("a loop with no key ring asked for %d commands", len(cmds))
	}
	if m.keyOpen {
		t.Fatal("a loop with no key ring opened a list")
	}
	if want := "this session cannot switch keys"; m.notice != want || !m.noticeErr {
		t.Fatalf("notice = %q err=%v, want %q", m.notice, m.noticeErr, want)
	}

	m.agent = nil
	m.command("/key")
	if want := "no session open"; m.notice != want || !m.noticeErr {
		t.Fatalf("notice = %q err=%v, want %q", m.notice, m.noticeErr, want)
	}
	if len(stub.setRecords()) != 0 {
		t.Errorf("a refused command switched the key to %v", stub.setRecords())
	}
}

// TestKeySwitchErrorIsTheNotice pins the loop's own failure: whatever SetKey
// answers is the notice, with the error flag set, and no list is left open.
func TestKeySwitchErrorIsTheNotice(t *testing.T) {
	m, _ := keyPicker(t)
	m.agent.(*keyStub).err = errors.New("pass: openrouter/personal: exit status 1")
	openKeyList(t, m)
	typeLine(m, "personal")
	m.key(tui.Key{Name: "enter"})
	if !m.noticeErr {
		t.Fatalf("a failed switch is not an error notice: %q", m.notice)
	}
	if want := "pass: openrouter/personal: exit status 1"; m.notice != want {
		t.Errorf("notice = %q, want the loop's error %q", m.notice, want)
	}
	if m.keyOpen {
		t.Error("a failed switch left the list open")
	}
}

// TestKeyPickerOpensByEnter pins the door the operator uses: the command picker
// lists /key, and enter on its row runs the same dispatch a typed line does.
//
// The row is reached with down and not by typing "/key", because the query ranks
// /keybindings first: the two share the prefix and the tie keeps the table
// order, which is the picker's rule for every shared prefix in the table.
func TestKeyPickerOpensByEnter(t *testing.T) {
	m, _ := keyPicker(t)
	typeLine(m, "/key")
	rows := m.settlePick()
	at := -1
	for i, want := range rows {
		if commandTable[want].Name == "/key" {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the picker does not list /key: %v", rows)
	}
	for i := 0; i < at; i++ {
		m.key(tui.Key{Name: "down"})
	}
	if cmds := m.key(tui.Key{Name: "enter"}); len(cmds) != 0 {
		t.Fatalf("the picked command asked for %d commands", len(cmds))
	}
	if !m.keyOpen {
		t.Fatalf("the picked command opened no list: %q", m.notice)
	}
}
