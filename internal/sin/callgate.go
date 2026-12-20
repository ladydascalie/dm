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
	"strings"
	"sync"
)

// gateRefusal is the error the model reads when the operator did not allow the
// call. Anything but the two picks refuses: a timeout, a decline, a typed
// answer and an ask error all read the same way, because the safe direction is
// to refuse.
const gateRefusal = "gate: the operator did not allow this call"

// The two answers that allow a call. The ask carries these labels verbatim, so
// the match is the label the operator picked and nothing else.
const (
	gatePickOnce    = "picked: Allow once"
	gatePickForever = "picked: Allow this exact call"
)

// callGate is the gate on callTool. It holds the registry's Asker, the allow
// store and a mutex, so two doors never put two questions at once. The store's
// Hash is the hash the session last knew: Append and SetGate move it with the
// file, and Changed compares against it, so a session never accuses itself of
// its own grant.
type callGate struct {
	mu    sync.Mutex
	asker Asker
	hooks Hooks
	log   *Session
	store *AllowStore
	// refused is why the store could not be read. A refused store trusts no
	// entry and takes no write, so the gate asks for every call rather than
	// running one the operator meant to gate.
	refused error
	// tainted records that the file changed under this session. It stays set
	// for the rest of the session, because writing the session's own grant back
	// would refresh the hash and launder every entry the tamper added. A
	// tainted store trusts no entry and takes no write.
	tainted bool
}

// newCallGate builds the gate for one session. A nil store with no refusal is a
// session whose workspace has no origin: the gate is off and nothing is stored.
func newCallGate(asker Asker, hooks Hooks, log *Session, store *AllowStore, refused error) *callGate {
	if hooks == nil {
		hooks = NopHooks{}
	}
	return &callGate{asker: asker, hooks: hooks, log: log, store: store, refused: refused}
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
	store, err := LoadAllowStore(cfg.Dir, cfg.Workspace, git)
	return newCallGate(asker, hooks, log, store, err)
}

// on reports whether the gate asks: the operator turned it on, or the store
// could not be read and every call therefore asks.
func (g *callGate) on() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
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
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.store == nil {
		return 0
	}
	return len(g.store.Entries)
}

// check decides one call. The gate off runs it. A stored entry runs it, unless
// the store changed on disk since this session read it: a store the model may
// have written trusts no entry, so the call asks and the question says why.
// Anything else asks, and only the two picks allow the call.
func (g *callGate) check(ctx context.Context, tool string, args json.RawMessage) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.onLocked() {
		return nil
	}
	changed := g.refused == nil && g.store.Changed()
	// A change under the session is remembered for good: the session's own next
	// write would move the hash and make every entry the tamper added look
	// trusted again.
	if changed {
		g.tainted = true
	}
	changed = changed || g.tainted
	if g.refused == nil && !changed && g.store.Allows(tool, args) {
		return nil
	}

	q := gateQuestion(tool, args, changed)
	if g.asker == nil {
		// No asker has no answer, so the gate refuses rather than runs
		// unattended. The answer channel is the only door to a yes.
		g.record(q, tool+" refused", "no asker: the gate fails closed")
		return errors.New(gateRefusal)
	}

	g.hooks.Status(StateBlocked, q.Question)
	answer, err := g.asker.Ask(ctx, AskRequest{
		Questions: []Question{q},
		Timeout:   gateTimeout,
		CallID:    callIDFrom(ctx),
	})
	g.hooks.Status(StateWorking, "")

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

// appendEntry writes one entry under the gate's lock. A refused or tainted
// store takes no write: a line added to a file nobody can trust would be a
// grant nothing reads.
func (g *callGate) appendEntry(tool string, args json.RawMessage) error {
	if g.refused != nil {
		return g.refused
	}
	if g.tainted {
		return errors.New("the allowlist changed on disk under this session, so this session adds no entry")
	}
	if g.store == nil {
		return errors.New("the gate has no allow store")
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
func (g *callGate) enable(git Git, dir, workspace string, on bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	repo := ResolveUpstream(git, workspace)
	if repo == "" {
		return errors.New("no git origin upstream: the gate is keyed by the repository's origin")
	}
	store := g.store
	if store == nil || store.Repo != repo {
		s, err := LoadAllowStore(dir, workspace, git)
		if err != nil {
			return err
		}
		if s.Repo != repo {
			return fmt.Errorf("the allow store belongs to %q, not %q", s.Repo, repo)
		}
		store = s
	}
	if err := store.SetGate(on); err != nil {
		return err
	}
	g.store, g.refused = store, nil
	return nil
}

// gateQuestion is the one question the gate puts. It shows the tool name and
// the exact call text and nothing else, so the operator sees the bytes they are
// consenting to. A store that changed on disk says so on its own line.
func gateQuestion(tool string, args json.RawMessage, changed bool) Question {
	call := string(args)
	if canon, err := CanonicalArgs(args); err == nil {
		call = canon
	}
	text := "Allow " + tool + "? " + call
	if changed {
		text += "\nThe allowlist changed on disk since this session read it, so no stored entry is trusted."
	}
	return Question{
		Header:   "Gate",
		Question: text,
		Options: []AskOption{
			{Label: "Allow once", Description: "Run this call now; ask again next time."},
			{Label: "Allow this exact call", Description: "Run it and add it to this repository's allowlist."},
		},
	}
}

// containsPick reports whether the answer carries the label, which is how the
// host hands a pick back. A label is a whole phrase, so an answer that reads
// "picked: Allow this exact call" carries the Allow once label too: the longer
// pick is tested first, and its own label is the one that names it.
func containsPick(answer, label string) bool {
	return strings.Contains(answer, label)
}
