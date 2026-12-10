package sin

import (
	"strings"
	"sync"
)

// The two doors a caller may use while a turn runs. A steer is a line the model
// reads with the results it just produced, so it changes the work in flight. A
// follow-up is the operator's next line, so the turn runs it instead of ending.
const (
	queueSteer    = "steer"
	queueFollowUp = "follow-up"
)

// queued is one line waiting for the loop, and the door it came through.
type queued struct {
	kind  string
	input string
}

// queue is what the key path writes and the turn goroutine reads: two kinds of
// line, one arrival order. A caller adds while the loop runs, so every field is
// behind the lock. A drain takes one kind and leaves the other, because the two
// are read at different moments of the turn.
type queue struct {
	mu    sync.Mutex
	items []queued
}

// add queues one line. Blank input is dropped here rather than sent: a user
// message with no content is a provider error, and an empty line says nothing.
func (q *queue) add(kind, input string) {
	if strings.TrimSpace(input) == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = append(q.items, queued{kind: kind, input: input})
}

// drain takes every line of one kind in arrival order and leaves the other kind
// waiting, which is what keeps a follow-up behind the steered work still
// flowing. The slice is nil when nothing of that kind waits, so a caller reads
// an empty drain as no work at all: no call, no record, no report.
func (q *queue) drain(kind string) []queued {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []queued
	keep := q.items[:0]
	for _, it := range q.items {
		if it.kind == kind {
			out = append(out, it)
			continue
		}
		keep = append(keep, it)
	}
	q.items = keep
	return out
}

// pending is every line still waiting, in arrival order, without taking it. A
// turn that is cut short reports these and leaves them for the next turn.
func (q *queue) pending() []queued {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]queued(nil), q.items...)
}

// take empties the queue and hands back everything it held, in arrival order.
// It is the operator's door, not the loop's: a view that restores the queued
// lines to the field must remove them here, or the turn would deliver a line
// the operator has already taken back.
func (q *queue) take() []queued {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.items
	q.items = nil
	return out
}
