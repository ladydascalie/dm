package sin

import (
	"context"
	"time"
)

// Report states. A host maps them to whatever it shows.
const (
	StateIdle    = "idle"
	StateWorking = "working"
	StateDone    = "done"
	StateError   = "error"
	StateBlocked = "blocked"
	StateNote    = "note"
)

// Hooks is how the harness tells its host what it is doing: the live status of
// the pane, and a record the operator finds wherever they are. Neither changes
// what the harness does; both change what the operator can see without watching.
type Hooks interface {
	// Status says what this session is doing. An empty message is idle.
	Status(state, msg string)
	// Post records one event on the session's key.
	Post(state, msg, session string)
}

// NopHooks is the inert default: a harness with no host runs and says nothing.
type NopHooks struct{}

// Status does nothing.
func (NopHooks) Status(string, string) {}

// Post does nothing.
func (NopHooks) Post(string, string, string) {}

// AskOption is one choice of a question: the label the operator picks and the
// line that says what it buys. A bare index means nothing to the model, so
// every choice carries its label back in the answer.
type AskOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Question is one question the model puts to the operator, with the choices it
// offers.
type Question struct {
	Question    string      `json:"question"`
	Header      string      `json:"header,omitempty"`
	Options     []AskOption `json:"options,omitempty"`
	MultiSelect bool        `json:"multiSelect,omitempty"`
}

// Boundary is the turn at a gate, as a host announces it: one line naming the
// decision, and the numbers below the line. The line and the bill are
// formatted by the loop, because the loop is the one place that knows whether
// the provider named a cost. An empty Cost means no cost is known.
type Boundary struct {
	Line      string // "continue after 96 rounds, $0.42 this turn"
	Rounds    int    // rounds this turn has run
	Allowance int    // rounds a Continue buys
	Cost      string // "$0.42", empty when unknown
}

// AskRequest is one ask: the questions, how long to wait, and the tool call that
// produced it, which a host may key the question by.
type AskRequest struct {
	Questions []Question
	Timeout   time.Duration
	CallID    string
	// Gate marks a boundary question the loop asks. The model's ask tool never
	// sets it, so a host can announce a gate without announcing every question.
	Gate bool
	// Boundary is the turn at a gate, for the host that announces it.
	Boundary Boundary
}

// Asker puts questions to the operator through the host and returns the answer
// as prose the model can act on. A harness without one has no ask tool, because
// a model that can ask and never be answered wastes the turn. The turn gate
// uses the same seam, so a host supplies one Asker for both doors.
type Asker interface {
	Ask(ctx context.Context, req AskRequest) (string, error)
}
