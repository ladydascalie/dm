package sin

// The worker side of an operator's esc: the turn writes one record the model
// reads, so a lane cut off at the keyboard does not go on believing the
// environment took its work away.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// heldStream serves one delta and then holds the stream open, so a cancel
// lands while the client is still reading the answer.
func heldStream(t *testing.T) *httptest.Server {
	t.Helper()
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
	return srv
}

// TestOperatorAbortWritesARecordTheModelReads proves the esc path: the turn
// ends with the cancellation, the log holds one abort record, the model reads
// it as a user line, and no fail record is written for a stop nobody failed at.
func TestOperatorAbortWritesARecordTheModelReads(t *testing.T) {
	srv := heldStream(t)
	a := testAgent(t, srv.URL)
	a.client.Router = nil
	ctx, cancel := context.WithCancelCause(context.Background())
	a.Stream = func(string) { cancel(ErrOperatorAbort) }

	err := a.Turn(ctx, "run the long job")
	if err == nil {
		t.Fatal("an aborted turn returned no error")
	}
	if !operatorAborted(ctx, err) {
		t.Fatalf("err = %v, want the operator's cancellation", err)
	}
	if recs := fails(a.log); len(recs) != 0 {
		t.Fatalf("an operator abort wrote %d fail records: %+v", len(recs), recs)
	}
	var aborts []Record
	for _, r := range a.log.Transcript() {
		if r.Kind == "abort" {
			aborts = append(aborts, r)
		}
	}
	if len(aborts) != 1 {
		t.Fatalf("abort records = %d, want 1", len(aborts))
	}
	if aborts[0].Note == "" {
		t.Error("the abort record names no actor")
	}
	// The model reads it: it is a user message in the context it is sent.
	msgs := a.log.contextMessages()
	var read string
	for _, m := range msgs {
		if m.Role == "user" && strings.Contains(m.Content, "operator aborted") {
			read = m.Content
		}
	}
	if read == "" {
		t.Fatalf("the model reads no abort line: %+v", msgs)
	}
	if !strings.Contains(read, "not broken") && !strings.Contains(read, "Nothing failed") {
		t.Errorf("the abort line does not say nothing failed: %q", read)
	}
}

// TestCancelWithNoCauseStillFails proves the boundary: a cancellation nobody
// chose is still a failure, and writes no abort record, so a shutdown or a dead
// host never reads to the model as the operator's decision.
func TestCancelWithNoCauseStillFails(t *testing.T) {
	srv := heldStream(t)
	a := testAgent(t, srv.URL)
	a.client.Router = nil
	ctx, cancel := context.WithCancel(context.Background())
	a.Stream = func(string) { cancel() }

	if err := a.Turn(ctx, "go"); err == nil {
		t.Fatal("a cancelled turn returned no error")
	}
	if recs := fails(a.log); len(recs) != 1 {
		t.Fatalf("fail records = %d, want 1", len(recs))
	}
	for _, r := range a.log.Transcript() {
		if r.Kind == "abort" {
			t.Fatalf("a cancel with no cause wrote an abort record: %+v", r)
		}
	}
}
