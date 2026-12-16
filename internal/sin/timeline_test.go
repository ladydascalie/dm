package sin

import (
	"strings"
	"testing"
	"time"
)

// TestTimelineShapeOfATracedTurn pins the exported shape field by field for a
// turn that ran with an endpoint. The trace column is the part a renderer must
// be able to tell apart, so it is the first thing this names.
func TestTimelineShapeOfATracedTurn(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	v := BuildStats(tracedFixture(id)).Timeline("t")

	if v.ID != "t" {
		t.Fatalf("id = %q", v.ID)
	}
	if want := []string{"test/model"}; strings.Join(v.Models, ",") != strings.Join(want, ",") {
		t.Fatalf("models = %v", v.Models)
	}
	if v.Totals.Turns != 1 || v.Totals.ModelCalls != 2 || v.Totals.ToolCalls != 1 || v.Totals.Locals != 1 {
		t.Fatalf("totals = %+v", v.Totals)
	}
	if v.Totals.Folds != 0 {
		t.Fatalf("folds = %d", v.Totals.Folds)
	}
	if v.Totals.In != 100 || v.Totals.Out != 10 || v.Totals.Cost != 0.001 {
		t.Fatalf("token totals = %+v", v.Totals)
	}
	if v.Totals.Wall != 3*time.Second {
		t.Fatalf("wall = %v, want 3s", v.Totals.Wall)
	}
	if v.Totals.Active != 3*time.Second || v.Totals.ModelTime != 2050*time.Millisecond || v.Totals.ToolTime != 400*time.Millisecond {
		t.Fatalf("durations = %+v", v.Totals)
	}
	if v.Surface.Calls != 1 || v.Surface.Fixed != 40 || v.Surface.Sys != 10 || v.Surface.Tools != 30 || v.Surface.Msg != 60 || v.Surface.Prompt != 100 {
		t.Fatalf("surface = %+v", v.Surface)
	}

	if len(v.Turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(v.Turns))
	}
	turn := v.Turns[0]
	if turn.N != 1 || turn.Prompt != "read a.txt" || turn.Cost != 0.001 {
		t.Fatalf("turn = %+v", turn)
	}
	if turn.Trace != id {
		t.Fatalf("trace = %q, want %q", turn.Trace, id)
	}
	if turn.Dur != 3*time.Second {
		t.Fatalf("turn duration = %v", turn.Dur)
	}
	wantStart := time.Date(2026, 12, 8, 22, 0, 0, 0, time.UTC)
	if !turn.Start.Equal(wantStart) {
		t.Fatalf("turn start = %v", turn.Start)
	}

	if len(turn.Events) != 4 {
		t.Fatalf("events = %d, want model, tool, model, local", len(turn.Events))
	}
	model := turn.Events[0]
	if model.Kind != "model" || model.Name != "model" || model.Offset != 0 || model.Dur != time.Second {
		t.Fatalf("model event = %+v", model)
	}
	if model.In != 100 || model.Out != 10 || model.Cost != 0.001 || model.Fixed != 40 {
		t.Fatalf("model event usage = %+v", model)
	}
	tool := turn.Events[1]
	if tool.Kind != "tool" || tool.Name != "read" || tool.Dur != 400*time.Millisecond || tool.Size != 5 {
		t.Fatalf("tool event = %+v", tool)
	}
	if tool.Offset != 1050*time.Millisecond {
		t.Fatalf("tool offset = %v, want 1.05s", tool.Offset)
	}
	if tool.Args != `{"path":"a.txt"}` {
		t.Fatalf("tool args = %q", tool.Args)
	}
	local := turn.Events[3]
	if local.Kind != "local" || local.Name != "!" || local.Text != "tree" || local.Dur != 250*time.Millisecond || local.Size != 4 {
		t.Fatalf("local event = %+v", local)
	}
	if local.Offset != 2750*time.Millisecond {
		t.Fatalf("local offset = %v, want 2.75s", local.Offset)
	}

	if len(v.Tools) != 1 || v.Tools[0].Name != "read" || v.Tools[0].Calls != 1 || v.Tools[0].Dur != 400*time.Millisecond || v.Tools[0].Size != 5 {
		t.Fatalf("tools = %+v", v.Tools)
	}
	if len(v.Fills) != 2 {
		t.Fatalf("fills = %+v", v.Fills)
	}
	// Largest first, and the model row is never a fill.
	if v.Fills[0].Name != "read" || v.Fills[0].Size != 5 || v.Fills[0].Turn != 1 || v.Fills[0].Label != `{"path":"a.txt"}` {
		t.Fatalf("top fill = %+v", v.Fills[0])
	}
	if v.Fills[1].Name != "!" || v.Fills[1].Label != "tree" {
		t.Fatalf("second fill = %+v", v.Fills[1])
	}
}

// TestTimelineShapeOfAnUntracedTurn proves the same shape carries an empty
// trace for a turn that ran with no endpoint, which is how a renderer knows to
// print no trace column.
func TestTimelineShapeOfAnUntracedTurn(t *testing.T) {
	v := BuildStats(statsFixture()).Timeline("t")
	if len(v.Turns) != 1 {
		t.Fatalf("turns = %d, want 1", len(v.Turns))
	}
	if v.Turns[0].Trace != "" {
		t.Fatalf("an untraced turn named a trace: %q", v.Turns[0].Trace)
	}
	// The rest of the shape is unchanged by the missing id.
	if v.Turns[0].N != 1 || len(v.Turns[0].Events) != 4 || v.Totals.ModelCalls != 2 {
		t.Fatalf("untraced shape = %+v", v.Turns[0])
	}
}

// TestTimelineCarriesTheFailures proves the failure block and the fold count
// reach the exported shape, since Render no longer walks the private structs.
func TestTimelineCarriesTheFailures(t *testing.T) {
	recs := failFixture("openrouter 500: upstream is busy\nafter a retry", "fold: the model returned no summary")
	recs = append(recs, Record{Kind: "compact", TS: "2026-12-08T22:00:09Z", Note: "3 messages"})
	v := BuildStats(recs).Timeline("t")
	if len(v.Failures) != 2 {
		t.Fatalf("failures = %+v", v.Failures)
	}
	if v.Failures[0].Source != "provider" || !strings.Contains(v.Failures[0].Text, "upstream is busy") {
		t.Fatalf("first failure = %+v", v.Failures[0])
	}
	if v.Failures[1].Source != "fold" {
		t.Fatalf("second failure = %+v", v.Failures[1])
	}
	if v.Failures[0].At.IsZero() {
		t.Fatal("a failure lost its time")
	}
	if v.Totals.Folds != 1 {
		t.Fatalf("folds = %d, want 1", v.Totals.Folds)
	}
}

// TestTimelineIsASnapshot proves the caller cannot reach back into the
// session's mutable state through the view: editing it changes nothing.
func TestTimelineIsASnapshot(t *testing.T) {
	st := BuildStats(statsFixture())
	v := st.Timeline("t")
	v.Models[0] = "hacked"
	v.Turns[0].Events[0].Name = "hacked"
	v.Tools[0].Name = "hacked"

	again := st.Timeline("t")
	if again.Models[0] != "test/model" {
		t.Fatalf("models = %v", again.Models)
	}
	if again.Turns[0].Events[0].Name != "model" {
		t.Fatalf("event = %+v", again.Turns[0].Events[0])
	}
	if again.Tools[0].Name != "read" {
		t.Fatalf("tool = %+v", again.Tools[0])
	}
}
