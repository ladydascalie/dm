package plan

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The plan says what the work is. The state says where it has got to. They are
// separate files on purpose: editing the plan must not lose the run, and the
// run must not rewrite the plan.
type State struct {
	Encounter string                 `json:"encounter"`
	PlanHash  string                 `json:"plan_hash,omitempty"`
	Token     string                 `json:"token,omitempty"` // per-run suffix, so two runs never share an agent name
	UpdatedAt string                 `json:"updated_at"`
	Units     map[string]UnitState   `json:"units"`
	Minions   map[string]MinionState `json:"minions"`
}

type UnitState struct {
	Status  string   `json:"status"`
	Note    string   `json:"note,omitempty"`
	At      string   `json:"at"`
	Files   []string `json:"files,omitempty"`
	Link    string   `json:"link,omitempty"` // a pull request or any URL: forge agnostic, http(s) only
	History []Change `json:"history,omitempty"`
	// PromptPending is set when the unit is marked working and cleared once
	// Prompt confirms the lane received the brief. A working unit with this set
	// may never have got its prompt, so reconcile delivers it again. A state
	// written before the field existed reads as confirmed, so an old encounter
	// does not re-prompt a fleet that is already working.
	PromptPending bool `json:"prompt_pending,omitempty"`
	// LaneHead is the lane branch's commit when the unit was dispatched. The
	// worktree guard counts the unit's changes from it, so a lane that commits
	// its own work cannot hide it behind an empty git status. A unit dispatched
	// before the guard landed carries none, and the guard then reads git status
	// alone: it is new, not retroactive.
	LaneHead string `json:"lane_head,omitempty"`
	// Landed records the merge that put this unit on an integration branch. A
	// cross-plan dep reads it: done alone does not mean the code is there.
	Landed *Landed `json:"landed,omitempty"`
}

// Landed is where a unit landed: the integration branch, the commit it was
// merged at, and when.
type Landed struct {
	Ref    string `json:"ref"`
	Commit string `json:"commit,omitempty"`
	At     string `json:"at"`
}

// String is the ref and commit as one token: ref@commit.
func (l Landed) String() string {
	if l.Commit == "" {
		return l.Ref
	}
	return l.Ref + "@" + l.Commit
}

type MinionState struct {
	Status    string `json:"status"`
	Note      string `json:"note,omitempty"`
	At        string `json:"at"`
	Pane      string `json:"pane,omitempty"`     // a hint, refreshed from the multiplexer whenever the lane is live
	Worktree  string `json:"worktree,omitempty"` // the path that holds the branch, resolved
	Branch    string `json:"branch,omitempty"`
	Head      string `json:"head,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Ahead     int    `json:"ahead,omitempty"`
	Dirty     int    `json:"dirty,omitempty"`
	Resumed   bool   `json:"resumed,omitempty"`
	Recreated bool   `json:"recreated,omitempty"`
}

type Change struct {
	At   string `json:"at"`
	From string `json:"from"`
	To   string `json:"to"`
	Note string `json:"note,omitempty"`
}

// Unit statuses, most urgent first. `dungeon status` prints sections in this
// order, so the top of the screen is the work that needs a human.
var unitStatuses = []string{
	"blocked", "failed", "working", "planned", "unproven", "rejected", "done", "canceled",
}

var unitStatusSet = toSet(unitStatuses)

var minionStatuses = []string{"spawned", "busy", "waiting", "lost", "absent"}

var minionStatusSet = toSet(minionStatuses)

func toSet(in []string) map[string]bool {
	m := make(map[string]bool, len(in))
	for _, v := range in {
		m[v] = true
	}
	return m
}

// An agent name is global. Two encounters that both declare w1 would
// otherwise share one agent, so a run carries a two-character token and every
// agent it starts is named <minion>-<token>, within dungeon's own 32-character
// name rule so every backend accepts it.
const (
	tokenLen      = 2
	agentNameMax  = 32 // dungeon's naming rule, not a backend's limit
	agentIDMax    = agentNameMax - 1 - tokenLen
	tokenTries    = 64
	tokenAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
)

// NewToken is injectable so a test can make the re-roll deterministic.
var NewToken = randomToken

func randomToken() string {
	var b [tokenLen]byte
	if _, err := rand.Read(b[:]); err == nil {
		for i := range b {
			b[i] = tokenAlphabet[int(b[i])%len(tokenAlphabet)]
		}
		return string(b[:])
	}
	// A clock is a poor source but the token is a label, not a secret.
	n := time.Now().UnixNano()
	for i := range b {
		b[i] = tokenAlphabet[n%int64(len(tokenAlphabet))]
		n /= int64(len(tokenAlphabet))
	}
	return string(b[:])
}

// agentName is the agent name for one minion: the minion id truncated to
// fit, a hyphen, then the token. Without a token it is the bare id, so a run
// that started before tokens keeps the agent it already has.
func agentName(token, minion string) string {
	if token == "" {
		return minion
	}
	if len(minion) > agentIDMax {
		minion = minion[:agentIDMax]
	}
	return minion + "-" + token
}

// AgentName is the agent name this run gives one minion.
func (s State) AgentName(minion string) string { return agentName(s.Token, minion) }

// PickToken draws whole tokens until none of the derived names is live. A
// token that collides anywhere is abandoned, so a live collision is impossible
// rather than merely unlikely.
func PickToken(agents map[string]Agent, minions []Minion, gen func() string) (string, error) {
	last := ""
	for i := 0; i < tokenTries; i++ {
		token := gen()
		clash := ""
		for _, m := range minions {
			name := agentName(token, m.ID)
			if _, live := agents[name]; live {
				clash = name
				break
			}
		}
		if clash == "" {
			return token, nil
		}
		last = clash
	}
	return "", fmt.Errorf("no free agent name after %d tokens: %s is already live; "+
		"stop the other run with dm plan down, or close that agent, then run dm plan up again",
		tokenTries, last)
}

// StatePath sits next to the plan, so one encounter is one directory.
func StatePath(planPath string) string {
	return filepath.Join(filepath.Dir(planPath), "state.json")
}

func LoadState(path string) (State, error) {
	s := State{
		Units:   map[string]UnitState{},
		Minions: map[string]MinionState{},
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if s.Units == nil {
		s.Units = map[string]UnitState{}
	}
	if s.Minions == nil {
		s.Minions = map[string]MinionState{}
	}
	s.migrate()
	return s, nil
}

// Save writes through a temporary file so a reader never sees half a state.
func SaveState(path string, s State) error {
	s.UpdatedAt = Now()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *State) SetUnit(id, status, note string) error {
	if !unitStatusSet[status] {
		return fmt.Errorf("unit status %q is not one of %s", status, strings.Join(unitStatuses, ", "))
	}
	s.recordStatus(id, status, note)
	return nil
}

// recordStatus writes the change without checking status, for a caller in this
// package that names one of the statuses above.
func (s *State) recordStatus(id, status, note string) {
	u := s.Units[id]
	u.History = append(u.History, Change{At: Now(), From: u.Status, To: status, Note: note})
	u.Status = status
	u.Note = note
	u.At = Now()
	if status != "working" {
		// The marker only means something on a working unit: leaving it set
		// would tell a later run to re-prompt a lane that has moved on.
		u.PromptPending = false
	}
	s.Units[id] = u
}

// SetLanded records the merge a unit landed on. A unit that never landed has
// no Landed, which is what a cross-plan dep checks.
func (s *State) SetLanded(id, ref, commit string) {
	u := s.Units[id]
	u.Landed = &Landed{Ref: ref, Commit: commit, At: Now()}
	s.Units[id] = u
}

// SetPromptPending records whether a working unit's prompt is still
// unconfirmed. dispatch calls it with true before the prompt is sent and with
// false once Prompt reports the text submitted.
func (s *State) SetPromptPending(id string, pending bool) {
	u := s.Units[id]
	u.PromptPending = pending
	s.Units[id] = u
}

// RecordLaneHead records where the unit's worktree stood when the unit was
// dispatched, for the paths guard to count the unit's changes from.
//
// ownLane says the unit writes, so the tree is its own lane. A writer keeps the
// first head: work its lane committed between two dispatches is still the
// unit's, and re-dispatching must not wipe that evidence. A reader owns no lane
// and reads another minion's tree, so it records the latest head: commits the
// fixer made between two dispatches are the fixer's work, and pinning a review
// to the first head blocks it for files it never wrote.
func (s *State) RecordLaneHead(id, head string, ownLane bool) {
	if head == "" {
		return
	}
	u := s.Units[id]
	if ownLane && u.LaneHead != "" {
		return
	}
	u.LaneHead = head
	s.Units[id] = u
}

// PromptIsPending reports whether a unit was marked working with a prompt whose
// delivery is not confirmed yet. A state without the field reads as confirmed.
func (s State) PromptIsPending(id string) bool {
	return s.Units[id].PromptPending
}

// Attach records a file the operator wants one click away from the unit: a
// brief, a report, a screenshot, a handoff note.
func (s *State) Attach(unit, path string) error {
	if path == "" {
		return fmt.Errorf("attach needs a path")
	}
	u := s.Units[unit]
	for _, f := range u.Files {
		if f == path {
			return nil
		}
	}
	u.Files = append(u.Files, path)
	if u.At == "" {
		u.At = Now()
	}
	s.Units[unit] = u
	return nil
}

func (s *State) SetMinion(id, status, note string) error {
	if !minionStatusSet[status] {
		return fmt.Errorf("minion status %q is not one of %s", status, strings.Join(minionStatuses, ", "))
	}
	m := s.Minions[id]
	m.Status, m.Note, m.At = status, note, Now()
	s.Minions[id] = m
	return nil
}

// LaneCut is what up learned about a lane's branch when it cut or reused the
// worktree. The facts go into the state and the brief, so the agent driving the
// lane sees the branch it inherited before it writes. It lives here because the
// state records it, and the state is the plan's.
type LaneCut struct {
	Path      string
	Branch    string
	Head      string
	Subject   string
	Ahead     int
	Dirty     int
	Resumed   bool
	Recreated bool
}

// SetLane records what the lane's branch was when up cut or reused it.
func (s *State) SetLane(id string, lane LaneCut) {
	m := s.Minions[id]
	m.Worktree, m.Branch = lane.Path, lane.Branch
	m.Head, m.Subject = lane.Head, lane.Subject
	m.Ahead, m.Dirty = lane.Ahead, lane.Dirty
	m.Resumed, m.Recreated = lane.Resumed, lane.Recreated
	s.Minions[id] = m
}

func (s *State) PinPane(id, pane string) { m := s.Minions[id]; m.Pane = pane; s.Minions[id] = m }

// renamed maps the first vocabulary onto the current one, so a state file
// written before the rename keeps reading correctly.
var renamed = map[string]string{
	"dispatched": "working",
	"returned":   "finished",
	"accepted":   "done",
	"unverified": "unproven",
}

func (s *State) migrate() {
	fix := func(v string) string {
		if to, ok := renamed[v]; ok {
			return to
		}
		return v
	}
	for id, u := range s.Units {
		u.Status = fix(u.Status)
		for i := range u.History {
			u.History[i].From = fix(u.History[i].From)
			u.History[i].To = fix(u.History[i].To)
		}
		s.Units[id] = u
	}
	for id, m := range s.Minions {
		m.Status = fix(m.Status)
		s.Minions[id] = m
	}
}

func (s State) UnitStatus(id string) string {
	if u, ok := s.Units[id]; ok && u.Status != "" {
		return u.Status
	}
	return "planned"
}

func (s State) MinionStatus(id string) string {
	if m, ok := s.Minions[id]; ok && m.Status != "" {
		return m.Status
	}
	return "absent"
}

// Now is the timestamp the state writes: UTC, RFC 3339.
func Now() string { return time.Now().UTC().Format(time.RFC3339) }
