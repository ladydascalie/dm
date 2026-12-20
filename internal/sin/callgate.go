package sin

// The tool gate: every tool call asks until the operator allows that exact
// call forever. It sits on callTool, the one path every door shares, so the
// model's direct call, a script's tools.<name> and an MCP tool all pass it and
// no tool name is exempt.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// gateRefusal is the error the model reads when the operator did not allow the
// call. Anything but the two picks refuses: a timeout, a decline, a typed
// answer and an ask error all read the same way, because the safe direction is
// to refuse.
const gateRefusal = "gate: the operator did not allow this call"

// The two answers that allow a call. The ask carries these labels verbatim, so
// the match is the label the operator picked and nothing else.
const (
	gatePickOnce    = "Allow once"
	gatePickForever = "Allow this exact call"
)

// callGate is the gate on callTool. It holds the registry's Asker, the allow
// store and a mutex, so two doors never put two questions at once. The store's
// Hash is the hash the session last knew: Append and SetGate move it with the
// file, and Changed compares against it, so a session never accuses itself of
// its own grant.
//
// stateMu guards the store and the three flags, and it is the one the painter
// takes through the header (GateOn, AllowCount, GateRepo): it is never held
// across Status, Ask or a hook, which is what keeps a frame from waiting on a
// question. askMu is a private question lock, held across the status calls and
// the ask, and no accessor takes it.
type callGate struct {
	// stateMu guards the store and the three flags. It is held only for the
	// short reads and writes: onLocked, count, repo, the Changed and
	// ResolveUpstream checks, Append, enable.
	stateMu sync.Mutex
	// askMu serializes the questions, so two doors never put two questions at
	// once. It is held only around the ask itself and no accessor takes it, so
	// the header never waits on a question.
	askMu     sync.Mutex
	asker     Asker
	hooks     Hooks
	log       *Session
	store     *AllowStore
	git       Git
	workspace string
	// refused is why the store could not be read. A refused store trusts no
	// entry and takes no write, so the gate asks for every call rather than
	// running one the operator meant to gate.
	refused error
	// tainted records that the file changed under this session. It stays set
	// for the rest of the session, because writing the session's own grant back
	// would refresh the hash and launder every entry the tamper added. A
	// tainted store trusts no entry and takes no write.
	tainted bool
	// moved records that the repository identity changed under this session:
	// the origin upstream no longer matches the repository the store is keyed
	// to. A moved identity trusts no entry and takes no write for the rest of
	// the session, because a grant in this session would otherwise land in the
	// other repository's file.
	moved bool
}

// newCallGate builds the gate for one session. A nil store with no refusal is a
// session whose workspace has no origin: the gate is off and nothing is stored.
// git and workspace are kept so the identity is resolved again at every gated
// call.
func newCallGate(asker Asker, hooks Hooks, log *Session, store *AllowStore, refused error, git Git, workspace string) *callGate {
	if hooks == nil {
		hooks = NopHooks{}
	}
	return &callGate{asker: asker, hooks: hooks, log: log, store: store, refused: refused, git: git, workspace: workspace}
}

// gateFor builds the session's gate from the config and the config directory.
// A config with no config directory is a harness with no gate: nothing to read
// and nowhere to write, so the gate is not built and every call runs as it
// stands. That keeps every test that builds a Config without one on the old
// path.
func gateFor(cfg Config, asker Asker, hooks Hooks, log *Session, git Git) *callGate {
	if cfg.Dir == "" {
		return nil
	}
	if git == nil {
		git = GitCommand
	}
	store, err := LoadAllowStore(cfg.Dir, cfg.Workspace, git)
	return newCallGate(asker, hooks, log, store, err, git, cfg.Workspace)
}

// on reports whether the gate asks: the operator turned it on, or the store
// could not be read and every call therefore asks.
func (g *callGate) on() bool {
	if g == nil {
		return false
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	return g.onLocked()
}

func (g *callGate) onLocked() bool {
	return g.refused != nil || (g.store != nil && g.store.Gate)
}

// count is how many calls the store allows.
func (g *callGate) count() int {
	if g == nil {
		return 0
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if g.store == nil {
		return 0
	}
	return len(g.store.Entries)
}

// repo is the repository identity the allowlist is keyed to: the store's own
// Repo when it has one, otherwise the upstream the workspace resolves to now.
// Empty is a workspace with no origin, which has no allowlist at all. The
// store's Repo wins after an origin moved, because that is the repository the
// grants on disk belong to, and a view that named the new origin would name a
// repository the store does not hold.
func (g *callGate) repo() string {
	if g == nil {
		return ""
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if g.store != nil && g.store.Repo != "" {
		return g.store.Repo
	}
	return ResolveUpstream(g.git, g.workspace)
}

// check decides one call. The gate off runs it. A stored entry runs it, unless
// the store changed on disk since this session read it, or the repository
// identity moved under the session: either one means no stored entry is worth
// trusting, so the call asks and the question says why. Anything else asks, and
// only the two picks allow the call.
//
// stateMu is let go before the question, so the frame that paints the header
// never waits on a gate: not for a status write, not for a five minute ask.
// askMu is held across the status calls and the ask, and no accessor takes it.
func (g *callGate) check(ctx context.Context, tool string, args json.RawMessage) error {
	if g == nil {
		return nil
	}
	on, notices, stored := g.decide(tool, args)
	if !on || stored {
		return nil
	}

	q := gateQuestion(tool, args, notices)
	if g.asker == nil {
		// No asker has no answer, so the gate refuses rather than runs
		// unattended. The answer channel is the only door to a yes.
		g.record(q, tool+" refused", "no asker: the gate fails closed")
		return errors.New(gateRefusal)
	}

	// The ask is the only thing askMu covers, and the log write after it is
	// outside it, so a slow fsync does not hold up the next question.
	answer, err := g.ask(ctx, q)
	if err != nil {
		g.record(q, tool+" refused", err.Error())
		return errors.New(gateRefusal)
	}
	switch {
	case containsPick(answer, gatePickForever):
		// The operator allowed the call forever, so the entry is written
		// before the call runs: a store that refuses the write refuses the
		// call rather than running one nothing remembers.
		if werr := g.appendEntry(tool, args); werr != nil {
			g.record(q, tool+" refused", "the allowlist was not written: "+werr.Error())
			return fmt.Errorf("%s: the allowlist was not written: %v", gateRefusal, werr)
		}
		g.record(q, tool+" allowed-forever", answer)
		return nil
	case containsPick(answer, gatePickOnce):
		g.record(q, tool+" allowed", answer)
		return nil
	}
	g.record(q, tool+" refused", answer)
	return errors.New(gateRefusal)
}

// ask puts the one question and returns the operator's answer. askMu covers the
// status calls and the ask and nothing else, so a second door waits for the
// question to finish, and no accessor waits on askMu at all.
func (g *callGate) ask(ctx context.Context, q Question) (string, error) {
	g.askMu.Lock()
	defer g.askMu.Unlock()

	g.hooks.Status(StateBlocked, q.Question)
	answer, err := g.asker.Ask(ctx, AskRequest{
		Questions: []Question{q},
		Timeout:   gateTimeout,
		CallID:    callIDFrom(ctx),
	})
	g.hooks.Status(StateWorking, "")
	return answer, err
}

// decide reads the gate state for one call under stateMu and lets the lock go
// before returning. on is whether the gate asks at all, notices is why it is
// asking anyway, and stored is whether a trusted entry allows this exact call.
func (g *callGate) decide(tool string, args json.RawMessage) (on bool, notices gateNotice, stored bool) {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if !g.onLocked() {
		return false, gateNotice{}, false
	}
	// The identity is resolved again at every gated call, and that one git call
	// per gated call is the price of the claim: `git remote set-url` inside the
	// workspace moves which store applies, so a grant read at session start
	// says nothing about the repository this call would run in. A session with
	// no workspace has no identity to read again, so it keeps the one it loaded.
	if g.workspace != "" && g.refused == nil && (g.moved || ResolveUpstream(g.git, g.workspace) != g.store.Repo) {
		g.moved = true
	}
	changed := g.refused == nil && g.store.Changed()
	// A change under the session is remembered for good: the session's own next
	// write would move the hash and make every entry the tamper added look
	// trusted again. A moved identity is remembered the same way.
	if changed {
		g.tainted = true
	}
	changed = changed || g.tainted
	notices = gateNotice{store: changed, repo: g.moved}
	stored = g.refused == nil && !notices.any() && g.store.Allows(tool, args)
	return true, notices, stored
}

// appendEntry writes one entry under stateMu. A refused or tainted store, and a
// repository whose identity moved, take no write: a line added to a file nobody
// can trust would be a grant nothing reads, and a line added after the origin
// moved would land in another repository's allowlist.
//
// An entry the store already holds is not written again. decide and append are
// two steps, so a second door that asked the same call before the first entry
// landed would add the same line twice. The duplicate is already a grant, so
// the answer is no error.
func (g *callGate) appendEntry(tool string, args json.RawMessage) error {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if g.refused != nil {
		return g.refused
	}
	if g.moved {
		return errors.New("the repository identity changed under this session, so this session adds no entry")
	}
	if g.tainted {
		return errors.New("the allowlist changed on disk under this session, so this session adds no entry")
	}
	if g.store == nil {
		return errors.New("the gate has no allow store")
	}
	if g.store.Allows(tool, args) {
		return nil
	}
	return g.store.Append(tool, args)
}

// record writes one gate decision to the session log. r.log is nil in a
// registry a listing builds, so a decision with no log records nothing.
func (g *callGate) record(q Question, note, answer string) {
	if g.log == nil {
		return
	}
	_ = g.log.gate(q.Question, note, answer)
}

// enable resolves the identity of the workspace and writes the toggle through
// its store, keeping every entry already there. A workspace with no origin has
// no identity to key a gate by, so the toggle is refused rather than stored
// somewhere nothing reads back.
//
// The toggle reads the file again. A store that refused to load is refused
// here too, because writing the toggle through the partial store would drop
// every record the reader could not parse. A file the operator fixed loads
// clean and the toggle works.
func (g *callGate) enable(git Git, dir, workspace string, on bool) error {
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	repo := ResolveUpstream(git, workspace)
	if repo == "" {
		return errors.New("no git origin upstream: the gate is keyed by the repository's origin")
	}
	// The operator toggles the repository this session opened in. A session
	// whose origin moved would otherwise write a toggle into another
	// repository's store, so it refuses and says so.
	if g.store != nil && g.store.Repo != "" && g.store.Repo != repo {
		return fmt.Errorf("the repository identity changed under this session: the store is keyed to %q, the origin is %q", g.store.Repo, repo)
	}
	store, err := LoadAllowStore(dir, workspace, git)
	if err != nil {
		return fmt.Errorf("the allow store did not load, so the toggle is not written: %w", err)
	}
	if store.Repo != repo {
		return fmt.Errorf("the allow store belongs to %q, not %q", store.Repo, repo)
	}
	if err := store.SetGate(on); err != nil {
		return err
	}
	// The operator acted on this repository now, so the session's memory of a
	// changed file is spent: the store just read is the one the toggle was
	// written through. A moved identity cannot reach here, because the refuse
	// above catches it.
	g.store, g.refused, g.tainted, g.moved = store, nil, false, false
	return nil
}

// gateNotice is why the gate is asking anyway: the store changed on disk, the
// repository identity moved, or neither. Both are named in the question, so the
// operator reads why a stored grant was not used.
type gateNotice struct {
	store bool
	repo  bool
}

func (n gateNotice) any() bool { return n.store || n.repo }

// gateQuestion is the one question the gate puts. It shows the tool name and
// then the call as a human reads it, one labelled line per argument, so the
// operator sees what they are consenting to. A store that changed on disk, or
// an identity that moved under the session, adds one line each.
//
// The display is only a display. Nothing here is parsed back: the match compares
// the tool name and CanonicalArgs.
func gateQuestion(tool string, args json.RawMessage, notice gateNotice) Question {
	notices := gateNoticeLines(notice)
	head := "Allow " + gateOneLine(tool) + "?"
	// The argument block gets what is left of the question cap after the Allow
	// line and the notices, and no more than gateCallBudget. A tool name long
	// enough to eat that block is cut the way a value is, with a marker naming
	// its real length, so the question still opens and the operator still reads
	// the call.
	if gateQuestionCap-len(head)-len(notices)-1 < gateMinCallBlock {
		head = "Allow " + gateClip(gateOneLine(tool), gateToolWidth) + "?"
	}
	budget := min(gateCallBudget, gateQuestionCap-len(head)-len(notices)-1)
	text := head
	if call := gateCallText(args, budget); call != "" {
		text += "\n" + call
	}
	text += notices
	return Question{
		Header:   "Gate",
		Question: text,
		Options: []AskOption{
			{Label: gatePickOnce, Description: "Run this call now; ask again next time."},
			{Label: gatePickForever, Description: "Run it and add it to this repository's allowlist."},
		},
	}
}

// The question's size limits, in bytes unless a comment says characters.
//
// gateQuestionCap is the most the whole question prints. The ask store refuses a
// question over 8000 bytes (ask.MaxQuestion, internal/ask/ask.go), so this leaves
// headroom, and the argument budget is computed from it at every question.
// gateCallBudget is the most the argument block prints on its own, so an ordinary
// call stays short even when the cap would allow more. gateMinCallBlock is the
// least the argument block is worth drawing: a tool name that would leave less
// than this is clipped. gateArgWidth and gateToolWidth are characters, the most
// one value and one tool name print when they have to be cut.
const (
	gateQuestionCap  = 7800
	gateCallBudget   = 6000
	gateMinCallBlock = 2000
	gateArgWidth     = 200
	gateToolWidth    = 200
)

// The two notice lines, verbatim. They are constants because the question's
// budget is measured against them.
const (
	gateStoreNotice = "The allowlist changed on disk since this session read it, so no stored entry is trusted."
	gateRepoNotice  = "The repository identity changed under this session, so no stored entry is trusted."
)

// gateNoticeLines is the notice lines for one ask, each with its leading
// newline, so the caller can measure them as part of the question.
func gateNoticeLines(n gateNotice) string {
	out := ""
	if n.store {
		out += "\n" + gateStoreNotice
	}
	if n.repo {
		out += "\n" + gateRepoNotice
	}
	return out
}

// gateCallText is the argument object as the operator reads it:
//
//	command  uname -a && echo "---" && date
//
// One labelled line per argument, keys in the order the match sorts them. A
// string value prints as written: only a line break folds, so no text the model
// chose can split the question. Any other value prints its compact JSON. An
// argument string that is not JSON, or is not an object, prints as it came: the
// question must never fail to draw.
//
// The whole call prints whenever it fits under budget, because Allow this exact
// call is a decision the operator has to read. Only a call too big for the ask
// store is clipped, and then each cut names the size it really was.
func gateCallText(args json.RawMessage, budget int) string {
	v, err := decodeArgs(args)
	if err != nil {
		raw := gateDefang("  " + gateOneLine(string(args)))
		return gateFit([]string{raw}, []string{gateClip(raw, gateArgWidth)}, len(args), budget)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		s, encErr := encodeNoEscape(v)
		if encErr != nil {
			s = string(args)
		}
		line := gateDefang("  " + gateOneLine(s))
		return gateFit([]string{line}, []string{gateClip(line, gateArgWidth)}, len(s), budget)
	}
	keys := make([]string, 0, len(obj))
	width := 0
	for k := range obj {
		keys = append(keys, k)
		width = max(width, utf8.RuneCountInString(gateOneLine(k)))
	}
	sort.Strings(keys)
	full := make([]string, 0, len(keys))
	clipped := make([]string, 0, len(keys))
	clippedWidth := 0
	for _, k := range keys {
		clippedWidth = max(clippedWidth, utf8.RuneCountInString(gateClip(gateOneLine(k), gateArgWidth)))
	}
	for _, k := range keys {
		head := "  " + gateOneLine(k)
		pad := strings.Repeat(" ", width-utf8.RuneCountInString(gateOneLine(k))+2)
		full = append(full, gateDefang(head+pad+gateValue(obj[k], 0)))
		// The clipped set shortens both the label and the value, so the columns
		// still line up after the cut.
		label := gateClip(gateOneLine(k), gateArgWidth)
		pad = strings.Repeat(" ", clippedWidth-utf8.RuneCountInString(label)+2)
		clipped = append(clipped, gateDefang("  "+label+pad+gateValue(obj[k], gateArgWidth)))
	}
	canon, cerr := CanonicalArgs(args)
	if cerr != nil {
		canon = string(args)
	}
	return gateFit(full, clipped, len(canon), budget)
}

// gateValue is one argument's value as a display line: a string prints raw, and
// anything else prints its compact JSON. Either way it is one line. A zero width
// prints the whole value; a positive one clips it and names the size it was.
func gateValue(v any, width int) string {
	s, ok := v.(string)
	if !ok {
		encoded, err := encodeNoEscape(v)
		if err != nil {
			encoded = fmt.Sprint(v)
		}
		s = encoded
	}
	line := gateOneLine(s)
	if width <= 0 {
		return line
	}
	return gateClip(line, width)
}

// gateOneLine keeps a value, a key, a tool name or a raw argument on one line.
//
// Only a line break folds: a newline, a carriage return and a tab become one
// space, and a run of them becomes one space. That is all the fold is for,
// because a newline the model chose must not draw a second line of the question.
//
// Every other character is left exactly as written, a run of spaces and a
// leading or trailing space included: the match compares the real bytes, so a
// display that folded them would let the operator read one command and allow
// another. A format or control character cannot be drawn, so it is replaced with
// a middle dot, which is visible and one line.
func gateOneLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	// pending is a fold waiting to be written: a run of line breaks draws one
	// space wherever it sits, the ends of the string included, so the fold never
	// silently drops a character the match compares.
	pending := false
	for _, r := range s {
		switch r {
		case '\n', '\r', '\t':
			pending = true
			continue
		}
		if pending {
			b.WriteByte(' ')
			pending = false
		}
		if unicode.IsControl(r) {
			b.WriteString("·")
			continue
		}
		b.WriteRune(r)
	}
	if pending {
		b.WriteByte(' ')
	}
	return b.String()
}

// gateClip cuts s to at most n characters. A cut value ends with an ellipsis and
// a marker naming the size it really was, so the operator reads how much of the
// call they are not seeing. The whole call is on disk either way: Allow this
// exact call stores the canonical bytes in the allowlist.
func gateClip(s string, n int) string {
	total := utf8.RuneCountInString(s)
	if total <= n {
		return s
	}
	marker := fmt.Sprintf("… (%d chars)", total)
	keep := max(1, n-utf8.RuneCountInString(marker)-1)
	return string([]rune(s)[:keep]) + " " + marker
}

// gateDefang keeps a display line from reading as a pick. The answer echoes the
// question, and a pick is read only from a line that starts with the marker, so
// an argument name the model chose must never become one. The rare line that
// would is quoted, which no longer starts with the marker.
func gateDefang(line string) string {
	if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, pickedLine) {
		return "  " + strconv.Quote(trimmed)
	}
	return line
}

// gateFit picks the display the question carries: the whole call when it fits
// under budget, and the clipped set with a marker naming the size of the argument
// string otherwise. The marker is the last line, so the operator reads a line
// saying what they are not seeing.
func gateFit(full, clipped []string, size, budget int) string {
	if joined := strings.Join(full, "\n"); len(joined) <= budget {
		return joined
	}
	marker := fmt.Sprintf("  … %d bytes of arguments, shown in part", size)
	room := budget - len(marker) - 1
	used := 0
	kept := make([]string, 0, len(clipped))
	for _, line := range clipped {
		if used+len(line)+1 > room {
			break
		}
		kept = append(kept, line)
		used += len(line) + 1
	}
	return strings.Join(append(kept, marker), "\n")
}

// pickedLine is the marker the host writes before the labels the operator
// picked. A pick is read from that marker alone, never from the answer text a
// model can spell through its own arguments.
const pickedLine = "picked: "

// containsPick reports whether the answer carries the label as a pick. Only a
// line whose trimmed text starts with the marker and whose remainder is the
// label exactly counts. The answer echoes the question, and the question
// carries the model's own argument JSON, so a match anywhere in the text would
// let the model spell the label that allows its own call. The longer label is
// tested first: "Allow this exact call" is not a line that reads "Allow once".
func containsPick(answer, label string) bool {
	for _, line := range strings.Split(answer, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), pickedLine)
		if ok && rest == label {
			return true
		}
	}
	return false
}
