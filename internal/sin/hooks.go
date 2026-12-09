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

// Question is one question the model puts to the operator. An option is a
// label, because a bare index means nothing to the model. A description sits
// beside its label at the same index, so a choice can say what it buys without
// the label carrying the explanation.
type Question struct {
	Question           string   `json:"question"`
	Header             string   `json:"header,omitempty"`
	Options            []string `json:"options,omitempty"`
	OptionDescriptions []string `json:"optionDescriptions,omitempty"`
	MultiSelect        bool     `json:"multiSelect,omitempty"`
}

// AskRequest is one ask: the questions, how long to wait, and the tool call that
// produced it, which a host may key the question by.
type AskRequest struct {
	Questions []Question
	Timeout   time.Duration
	CallID    string
}

// Asker puts questions to the operator through the host and returns the answer
// as prose the model can act on. A harness without one has no ask tool, because
// a model that can ask and never be answered wastes the turn. The turn gate
// uses the same seam, so a host supplies one Asker for both doors.
type Asker interface {
	Ask(ctx context.Context, req AskRequest) (string, error)
}
