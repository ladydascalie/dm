package sin

// The steer and the follow-up queue: the moments a turn takes new lines. A
// steer lands at the top of a turn, after a tool batch, and before a turn that
// would stop on a tool-less answer returns; a follow-up lands when the model
// asks for no tools. A turn cut short reports what it left waiting.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// steerOnResult queues a steer the moment the loop reports the first tool
// result of a batch, which is the moment before its own drain. The steer is
// queued from the key path's side of the seam, so the test drives the same door
// a view does.
func steerOnResult(a *Agent, text string) func(Turn) {
	var once sync.Once
	return func(s Turn) {
		if s.Kind != "result" {
			return
		}
		once.Do(func() { a.Steer(text) })
	}
}

// TestSteerLandsAfterTheToolBatch proves the steer drain: the line is queued
// while the turn runs, appended as a user message after the batch's last
// result, and the model reads it on the very next call.
func TestSteerLandsAfterTheToolBatch(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	a.Steps = steerOnResult(a, "stop reading and write the report")

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want the tool round and the answer", srv.count())
	}
	// The steer is on the wire of the second call, after the tool result.
	second := srv.body(t, 1)
	if !strings.Contains(second, "stop reading and write the report") {
		t.Fatalf("the steer never reached the model: %s", second)
	}
	if strings.Index(second, `"tool"`) > strings.Index(second, "stop reading and write the report") {
		t.Fatalf("the steer arrived before the tool result: %s", second)
	}

	// It is in the log as a user message, after the result, so the transcript
	// shows it in the place it was read.
	msgs := a.log.messages()
	at := -1
	for i, m := range msgs {
		if m.Role == "user" && m.Content == "stop reading and write the report" {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the steer is not in the log: %+v", msgs)
	}
	if msgs[at-1].Role != "tool" {
		t.Fatalf("the steer landed after %q, want the tool result", msgs[at-1].Role)
	}
}

// TestSteerQueuedBetweenTurnsLandsInTheFirstCall proves pi's first drain: a line
// typed while the lane sat idle is in the run's first model call, not waiting
// for a tool batch that may never come.
func TestSteerQueuedBetweenTurnsLandsInTheFirstCall(t *testing.T) {
	srv := newAnswerServer(t, streamText("done", 10, 5))
	a := gateAgent(t, srv.URL, Config{}, Options{})
	a.Steer("read the brief first")
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want the one call that carries the steer", srv.count())
	}
	first := srv.body(t, 0)
	if !strings.Contains(first, "read the brief first") {
		t.Fatalf("the steer never reached the first call: %s", first)
	}
	// The opening line is still first: the steer follows it.
	if strings.Index(first, `"content":"go"`) > strings.Index(first, "read the brief first") {
		t.Fatalf("the steer arrived before the opening line: %s", first)
	}
	if left := a.q.pending(); len(left) != 0 {
		t.Fatalf("the queue still holds %+v", left)
	}
	// Delivered once, through the opening line's path: one record, no report.
	count := 0
	for _, m := range a.log.messages() {
		if m.Content == "read the brief first" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the steer is in the log %d times, want once", count)
	}
	users := stepsOf(steps, "user")
	if len(users) != 2 || users[1].Name != "steer" {
		t.Fatalf("user steps = %+v, want the opening line and the steer", users)
	}
}

// TestSteerQueuedWhileTheAnswerStreamsLandsInThatTurn proves pi's second drain:
// a steer that arrives as the model finishes is appended and delivered before
// the turn returns, so it is not left for an unrelated turn's tool batch.
func TestSteerQueuedWhileTheAnswerStreamsLandsInThatTurn(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("first answer", 10, 5),
		streamText("second answer", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{})
	var once sync.Once
	a.Stream = func(string) { once.Do(func() { a.Steer("stop and write the report") }) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want the answer and the steer's call", srv.count())
	}
	if second := srv.body(t, 1); !strings.Contains(second, "stop and write the report") {
		t.Fatalf("the steer never reached the model: %s", second)
	}
	if left := a.q.pending(); len(left) != 0 {
		t.Fatalf("the turn returned with %+v still queued", left)
	}
	// The steer follows the answer it interrupted, so the transcript reads in
	// the order the turn ran.
	msgs := a.log.messages()
	at := -1
	for i, m := range msgs {
		if m.Role == "user" && m.Content == "stop and write the report" {
			at = i
		}
	}
	if at < 1 || msgs[at-1].Role != "assistant" {
		t.Fatalf("the steer landed at %d in %+v, want it after the answer", at, msgs)
	}
}

// TestSteerIsReadBeforeTheFollowUpAtAStop proves the ordering at the moment the
// model stops: the steer lands first because it changes the work in flight, and
// the follow-up is read once no steer is left.
func TestSteerIsReadBeforeTheFollowUpAtAStop(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("first answer", 10, 5),
		streamText("second answer", 10, 5),
		streamText("third answer", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{})
	var once sync.Once
	a.Stream = func(string) {
		once.Do(func() {
			a.Steer("a steer")
			a.FollowUp("next line")
		})
	}

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 3 {
		t.Fatalf("requests = %d, want the answer, the steer's call and the follow-up's", srv.count())
	}
	if second := srv.body(t, 1); !strings.Contains(second, "a steer") || strings.Contains(second, "next line") {
		t.Fatalf("the second call = %s, want the steer alone", second)
	}
	if third := srv.body(t, 2); !strings.Contains(third, "next line") {
		t.Fatalf("the follow-up never reached the model: %s", third)
	}
	if left := a.q.pending(); len(left) != 0 {
		t.Fatalf("the queue still holds %+v", left)
	}
}

// TestSteerReportsItsKind proves the view can tell a steer from the opening
// line: both are user steps, and only the steer names itself.
func TestSteerReportsItsKind(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	var mu sync.Mutex
	var steps []Turn
	a.Steps = func(s Turn) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
		if s.Kind == "result" {
			a.Steer("a steer")
		}
	}

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	users := stepsOf(steps, "user")
	if len(users) != 2 {
		t.Fatalf("user steps = %+v, want the opening line and the steer", users)
	}
	if users[0].Name != "" {
		t.Fatalf("the opening line names %q, want nothing", users[0].Name)
	}
	if users[1].Name != "steer" {
		t.Fatalf("the delivered step names %q, want steer", users[1].Name)
	}
}

// TestFollowUpRunsOneMoreCall proves the follow-up drain: the model asked for no
// tools, a follow-up was waiting, so the turn runs another call instead of
// returning.
func TestFollowUpRunsOneMoreCall(t *testing.T) {
	srv := newAnswerServer(t,
		streamText("first answer", 10, 5),
		streamText("second answer", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	var once sync.Once
	// The follow-up arrives while the first call streams, which is the only
	// moment the loop is inside the model and the key path is free.
	a.Stream = func(string) {
		once.Do(func() { a.FollowUp("and then the tests") })
	}

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 2 {
		t.Fatalf("requests = %d, want the answer and the follow-up's call", srv.count())
	}
	if second := srv.body(t, 1); !strings.Contains(second, "and then the tests") {
		t.Fatalf("the follow-up never reached the model: %s", second)
	}
	if left := a.q.pending(); len(left) != 0 {
		t.Fatalf("the queue still holds %+v", left)
	}
}

// TestFollowUpWaitsForSteeredWork proves the ordering: a follow-up that arrives
// while a steer is still flowing is not delivered at the tool boundary, only
// when the model asks for no tools.
func TestFollowUpWaitsForSteeredWork(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done", 10, 5),
		streamText("and more", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	var once sync.Once
	a.Steps = func(s Turn) {
		if s.Kind != "result" {
			return
		}
		once.Do(func() {
			a.FollowUp("next line")
			a.Steer("a steer")
		})
	}

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	// The second call carries the steer and not the follow-up.
	second := srv.body(t, 1)
	if !strings.Contains(second, "a steer") {
		t.Fatalf("the steer never reached the model: %s", second)
	}
	if strings.Contains(second, "next line") {
		t.Fatalf("the follow-up was delivered with the steer: %s", second)
	}
	// The third call carries the follow-up.
	if third := srv.body(t, 2); !strings.Contains(third, "next line") {
		t.Fatalf("the follow-up never reached the model: %s", third)
	}
}

// TestEmptyQueueChangesNothing proves the empty case: no extra call, no extra
// record, no extra report.
func TestEmptyQueueChangesNothing(t *testing.T) {
	srv := newAnswerServer(t, streamText("done", 10, 5))
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if srv.count() != 1 {
		t.Fatalf("requests = %d, want one", srv.count())
	}
	if users := stepsOf(steps, "user"); len(users) != 1 || users[0].Name != "" {
		t.Fatalf("user steps = %+v, want the opening line alone", users)
	}
	for _, s := range steps {
		if s.Name == "queue" {
			t.Fatalf("an empty queue reported %+v", s)
		}
	}
	msgs := a.log.messages()
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the line and the answer", len(msgs))
	}
}

// handOffAsker queues a line and then hands off, so the test puts a line in the
// queue at the exact moment the turn decides to stop.
type handOffAsker struct {
	queue func()
	asked bool
}

func (h *handOffAsker) Ask(context.Context, AskRequest) (string, error) {
	if !h.asked {
		h.asked = true
		h.queue()
	}
	return answerHandOff, nil
}

// TestHandOffKeepsAndReportsTheQueue proves a gate Hand off leaves the queue
// alone and says so: the lines survive for the next turn, and a step names them.
func TestHandOffKeepsAndReportsTheQueue(t *testing.T) {
	srv := newAnswerServer(t,
		streamCall("bogus", 10, 5),
		streamText("done: handed off", 10, 5),
	)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 1})
	ask := &handOffAsker{queue: func() {
		a.Steer("a steer")
		a.FollowUp("a follow-up")
	}}
	a.asker = ask
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	left := a.q.pending()
	if len(left) != 2 || left[0].input != "a steer" || left[1].input != "a follow-up" {
		t.Fatalf("queued = %+v, want both lines in arrival order", left)
	}
	var report Turn
	for _, s := range steps {
		if s.Name == "queue" {
			report = s
		}
	}
	if report.Kind != "result" || !strings.Contains(report.Text, "2 left queued") {
		t.Fatalf("steps = %+v, want a queue report", steps)
	}
	if !strings.Contains(report.Text, "a steer") || !strings.Contains(report.Text, "a follow-up") {
		t.Fatalf("the report names no line: %q", report.Text)
	}
	// The lines are not in the log: they were never delivered.
	for _, m := range a.log.messages() {
		if m.Content == "a steer" || m.Content == "a follow-up" {
			t.Fatalf("a cut-short turn delivered %q", m.Content)
		}
	}
}

// TestEscKeepsAndReportsTheQueue proves the esc path: a cancelled context ends
// the turn, the queue survives, and the report names it.
func TestEscKeepsAndReportsTheQueue(t *testing.T) {
	// The server holds the stream open after its first delta, so the cancel
	// lands while the client is still reading: that is the esc the view sends.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"half"}}]}`+"\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	a := gateAgent(t, srv.URL, Config{}, Options{Rounds: 8})
	ctx, cancel := context.WithCancel(context.Background())
	a.Stream = func(string) {
		a.Steer("a steer")
		cancel()
	}
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }

	if err := a.Turn(ctx, "go"); err == nil {
		t.Fatal("a cancelled turn returned no error")
	}
	if left := a.q.pending(); len(left) != 1 || left[0].input != "a steer" {
		t.Fatalf("queued = %+v, want the steer kept", left)
	}
	found := false
	for _, s := range steps {
		if s.Name == "queue" && strings.Contains(s.Text, "a steer") {
			found = true
		}
	}
	if !found {
		t.Fatalf("steps = %+v, want a queue report", steps)
	}
}

// TestQueueIsSafeUnderTheKeyPath proves the door is safe to call while the loop
// reads: many writers, one drain, and nothing lost or doubled.
func TestQueueIsSafeUnderTheKeyPath(t *testing.T) {
	var q queue
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.add(queueSteer, strings.Repeat("s", i+1))
			q.add(queueFollowUp, strings.Repeat("f", i+1))
		}()
	}
	wg.Wait()

	steers := q.drain(queueSteer)
	follows := q.drain(queueFollowUp)
	if len(steers) != 8 || len(follows) != 8 {
		t.Fatalf("drained %d steers and %d follow-ups, want 8 each", len(steers), len(follows))
	}
	if left := q.pending(); len(left) != 0 {
		t.Fatalf("the queue still holds %+v", left)
	}
	// A blank line is not a message: it is dropped at the door.
	q.add(queueSteer, "   ")
	if left := q.pending(); len(left) != 0 {
		t.Fatalf("a blank line was queued: %+v", left)
	}
}

// TestTakeEmptiesTheQueue proves the operator's door: it hands back every line
// in arrival order and leaves nothing for the turn to deliver.
func TestTakeEmptiesTheQueue(t *testing.T) {
	var q queue
	q.add(queueSteer, "one")
	q.add(queueFollowUp, "two")
	q.add(queueSteer, "three")

	got := q.take()
	if len(got) != 3 || got[0].input != "one" || got[1].input != "two" || got[2].input != "three" {
		t.Fatalf("take = %+v, want every line in arrival order", got)
	}
	if left := q.pending(); len(left) != 0 {
		t.Fatalf("take left %+v, want an empty queue", left)
	}
	if again := q.take(); len(again) != 0 {
		t.Fatalf("a second take returned %+v, want nothing", again)
	}
}
