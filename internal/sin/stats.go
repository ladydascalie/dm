package sin

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// The timetable is derived, never stored: every model call and tool call is a
// record with a timestamp, so the order, the duration and the cost are all
// recoverable from the log. Nothing here writes.

// Stats is one session's timetable.
type Stats struct {
	models      []string
	turns       []*turnStats
	tools       map[string]*toolStats
	in          int
	out         int
	cost        float64
	costUnknown bool
	first       time.Time
	wall        time.Duration
	modelCalls  int
	locals      int
	surface     surface
	folds       int
	fails       []failure
}

type turnStats struct {
	n           int
	start       time.Time
	end         time.Time
	prompt      string
	events      []*event
	in          int
	out         int
	cost        float64
	costUnknown bool
	// trace is the trace id of the turn, read off the records it wrote. Empty
	// for a turn that ran with no endpoint, which is what an untraced session
	// writes: no trace field at all.
	trace string
}

// ReqChars is what one request was made of, in characters.
type ReqChars struct {
	Sys   int `json:"sys"`
	Tools int `json:"tools"`
	Msgs  int `json:"msgs"`
}

// failure is one fail record: when it happened, which part of the harness
// raised it, and what it said.
type failure struct {
	at     time.Time
	source string
	text   string
}

type surface struct {
	calls  int
	fixed  int // tokens spent on the system prompt and tool schemas
	sys    int // the system prompt's share of fixed
	tools  int // the tool schemas' share of fixed
	msg    int // tokens spent on the conversation
	prompt int // all prompt tokens seen
}

type event struct {
	kind        string // model, tool, local
	name        string
	at          time.Time
	dur         time.Duration
	args        string
	text        string
	in          int
	out         int
	cost        float64
	costUnknown bool
	size        int
	fixed       int
}

type toolStats struct {
	calls int
	dur   time.Duration
	size  int
}

// BuildStats folds the log into the timetable.
func BuildStats(recs []Record) *Stats {
	st := &Stats{tools: map[string]*toolStats{}}
	pending := map[string]ToolCall{}
	prevAssistant := false
	var cur *turnStats
	var prev time.Time
	var lastModel *event
	models := map[string]bool{}

	for _, r := range recs {
		ts, err := time.Parse(time.RFC3339Nano, r.TS)
		if err != nil {
			continue
		}
		if st.first.IsZero() {
			st.first = ts
		}
		gap := time.Duration(0)
		if !prev.IsZero() {
			gap = ts.Sub(prev)
		}
		prev = ts

		// A usage record belongs to the assistant message just before it. A fold
		// call writes one too, and that one belongs to no turn's model event.
		attach := prevAssistant
		prevAssistant = false
		// Every record a traced turn writes carries the turn's trace id, so the
		// first one names the tree. The turn may be opened by this record, which
		// is why this reads the value after the switch below sets cur.
		trace := r.Trace

		switch r.Kind {
		case "compact":
			st.folds++
			if cur == nil {
				cur = &turnStats{n: len(st.turns) + 1, start: ts, end: ts}
				st.turns = append(st.turns, cur)
			}
			cur.events = append(cur.events, &event{
				kind: "fold",
				name: "fold",
				at:   ts.Add(-gap),
				dur:  gap,
				text: r.Note,
				size: len(r.Body),
			})
			cur.end = ts

		case "msg":
			if r.Msg == nil {
				continue
			}
			switch r.Msg.Role {
			case "user":
				// A turn ends at its last event, never at the next prompt: the
				// gap while the operator reads is idle, not spent.
				cur = &turnStats{n: len(st.turns) + 1, start: ts, end: ts, prompt: r.Msg.Content}
				st.turns = append(st.turns, cur)
			case "assistant":
				if cur == nil {
					cur = &turnStats{n: len(st.turns) + 1, start: ts, end: ts}
					st.turns = append(st.turns, cur)
				}
				ev := &event{kind: "model", name: "model", at: ts.Add(-gap), dur: gap}
				cur.events = append(cur.events, ev)
				lastModel = ev
				st.modelCalls++
				cur.end = ts
				prevAssistant = true
				for _, call := range r.Msg.ToolCalls {
					pending[call.ID] = call
				}
				if r.Msg.Content != "" {
					ev.text = r.Msg.Content
				}
			case "tool":
				call := pending[r.Msg.ToolCallID]
				ev := &event{
					kind: "tool",
					name: call.Function.Name,
					at:   ts.Add(-gap),
					dur:  gap,
					args: call.Function.Arguments,
					size: len(r.Msg.Content),
				}
				if cur != nil {
					cur.events = append(cur.events, ev)
					cur.end = ts
				}
				t := st.tools[ev.name]
				if t == nil {
					t = &toolStats{}
					st.tools[ev.name] = t
				}
				t.calls++
				t.dur += ev.dur
				t.size += ev.size
			}

		case "usage":
			if r.Usage == nil {
				continue
			}
			if r.Model != "" {
				models[r.Model] = true
			}
			st.in += r.Usage.PromptTokens
			st.out += r.Usage.CompletionTokens
			st.cost += r.Usage.Cost
			st.costUnknown = st.costUnknown || r.Usage.CostUnknown
			fixed := 0
			if r.Chars != nil {
				total := r.Chars.Sys + r.Chars.Tools + r.Chars.Msgs
				if total > 0 && r.Usage.PromptTokens > 0 {
					fixed = int(float64(r.Usage.PromptTokens) * float64(r.Chars.Sys+r.Chars.Tools) / float64(total))
					msgTok := r.Usage.PromptTokens - fixed
					s := &st.surface
					s.calls++
					s.fixed += fixed
					s.msg += msgTok
					s.prompt += r.Usage.PromptTokens
					s.sys += fixed * r.Chars.Sys / max(1, r.Chars.Sys+r.Chars.Tools)
					s.tools += fixed * r.Chars.Tools / max(1, r.Chars.Sys+r.Chars.Tools)
				}
			}
			if attach && lastModel != nil {
				lastModel.in = r.Usage.PromptTokens
				lastModel.out = r.Usage.CompletionTokens
				lastModel.cost = r.Usage.Cost
				lastModel.costUnknown = r.Usage.CostUnknown
				lastModel.fixed = fixed
			}
			if cur != nil {
				cur.in += r.Usage.PromptTokens
				cur.out += r.Usage.CompletionTokens
				cur.cost += r.Usage.Cost
				cur.costUnknown = cur.costUnknown || r.Usage.CostUnknown
			}

		case "usage-unknown":
			// A custom call that reported no usage. The session, its turn and the
			// assistant message just before it carry an unknown cost.
			st.costUnknown = true
			if cur != nil {
				cur.costUnknown = true
			}
			if attach && lastModel != nil {
				lastModel.costUnknown = true
			}

		case "fail":
			st.fails = append(st.fails, failure{at: ts, source: r.Note, text: r.Body})

		case "cmd":
			if cur == nil {
				// A local command can run before the first prompt.
				cur = &turnStats{n: len(st.turns) + 1, start: ts, end: ts}
				st.turns = append(st.turns, cur)
			}
			ev := &event{
				kind: "local",
				name: "!",
				at:   ts.Add(-time.Duration(r.Ms) * time.Millisecond),
				dur:  time.Duration(r.Ms) * time.Millisecond,
				text: r.Note,
				size: len(r.Body),
			}
			cur.events = append(cur.events, ev)
			cur.end = ts
			st.locals++
		}

		if cur != nil && cur.trace == "" && trace != "" {
			cur.trace = trace
		}
	}
	if !st.first.IsZero() {
		st.wall = prev.Sub(st.first)
	}

	for m := range models {
		st.models = append(st.models, m)
	}
	sort.Strings(st.models)
	return st
}

func dur(d time.Duration) string {
	switch {
	case d <= 0:
		return "-"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// offset is a position on the turn clock, never a duration.
func offset(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func size(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%s %ss", comma(n), word)
}

func comma(n int) string {
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// bar draws a run of blocks, so the slow item in a turn is visible at a glance.
func bar(d, longest time.Duration, width int) string {
	if d <= 0 || longest <= 0 {
		return ""
	}
	n := int(float64(d) / float64(longest) * float64(width))
	return strings.Repeat("█", max(1, n))
}

func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// Render writes the timetable for a session id. It reads the exported
// Timeline, so another renderer and this one draw from one walk of the records.
func (s *Stats) Render(w io.Writer, id string) {
	v := s.Timeline(id)
	fmt.Fprintf(w, "session %s", v.ID)
	if len(v.Models) > 0 {
		fmt.Fprintf(w, "  ·  %s", strings.Join(v.Models, ", "))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "%s · %s · %s · %s local",
		plural(v.Totals.Turns, "turn"), plural(v.Totals.ModelCalls, "model call"),
		plural(v.Totals.ToolCalls, "tool call"), comma(v.Totals.Locals))
	if v.Totals.Folds > 0 {
		fmt.Fprintf(w, " · %s", plural(v.Totals.Folds, "fold"))
	}
	fmt.Fprintln(w)

	fmt.Fprintf(w, "wall %s · %s in turns · model %s · tools %s\n",
		dur(v.Totals.Wall), dur(v.Totals.Active), dur(v.Totals.ModelTime), dur(v.Totals.ToolTime))
	fmt.Fprintf(w, "%s in / %s out · %s\n", comma(v.Totals.In), comma(v.Totals.Out), timelineCost(v.Totals.Cost, v.Totals.CostUnknown))

	// A failure is the one thing a reader needs without the log: the count so
	// the shape is plain, and the last three so the cause is too.
	if len(v.Failures) > 0 {
		fmt.Fprintf(w, "\n%s\n", plural(len(v.Failures), "failure"))
		shown := v.Failures
		if len(shown) > 3 {
			shown = shown[len(shown)-3:]
		}
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, f := range shown {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n",
				f.At.Local().Format("15:04:05"), f.Source, clipLine(f.Text, 96))
		}
		_ = tw.Flush()
	}

	if v.Surface.Calls > 0 {
		fmt.Fprintln(w, "\nsurface")
		calls := v.Surface.Calls
		fixed := v.Surface.Fixed / calls
		share := 0
		if v.Surface.Prompt > 0 {
			share = v.Surface.Fixed * 100 / v.Surface.Prompt
		}
		fmt.Fprintf(w, "  fixed per call  ~%s tok    %d%% of all input\n", comma(fixed), share)
		fmt.Fprintf(w, "    system        ~%s tok\n", comma(v.Surface.Sys/calls))
		fmt.Fprintf(w, "    tools         ~%s tok\n", comma(v.Surface.Tools/calls))
		fmt.Fprintf(w, "  transcript      ~%s tok per call, on average\n", comma(v.Surface.Msg/calls))
	}

	if len(v.Turns) == 0 {
		return
	}

	var longest time.Duration
	for _, t := range v.Turns {
		for _, e := range t.Events {
			longest = max(longest, e.Dur)
		}
	}

	fmt.Fprintln(w, "\ntimetable")
	for _, t := range v.Turns {
		// A traced turn names its trace, all 32 hex characters, so a row pastes
		// into a backend's search. An untraced turn prints no column at all,
		// which is the same rule the model row follows for a log that names no
		// model.
		line := fmt.Sprintf("turn %d · %s · %s · %s",
			t.N, t.Start.Local().Format("15:04:05"), dur(t.Dur), timelineCost(t.Cost, t.CostUnknown))
		if t.Trace != "" {
			line += " · trace " + t.Trace
		}
		fmt.Fprintf(w, "\n%s\n", line)
		if t.Prompt != "" {
			fmt.Fprintf(w, "  \"%s\"\n", clipLine(t.Prompt, 96))
		}
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, e := range t.Events {
			label := e.Name
			if e.Kind == "local" {
				label = "! " + clipLine(e.Text, 40)
			}
			fmt.Fprintf(tw, "  +%s\t%s\t%s\t%s\t%s\n",
				offset(e.Offset), label, dur(e.Dur), bar(e.Dur, longest, 10), detail(e))
		}
		_ = tw.Flush()
	}

	if len(v.Tools) > 0 {
		fmt.Fprintln(w, "\ntools")
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, t := range v.Tools {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s out\n", t.Name, plural(t.Calls, "call"), dur(t.Dur), size(t.Size))
		}
		_ = tw.Flush()
	}

	// The context block answers the cost question the totals cannot: which tool
	// actually filled the prompt.
	if len(v.Fills) == 0 {
		return
	}
	fmt.Fprintln(w, "\ncontext")
	tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
	for _, f := range v.Fills {
		fmt.Fprintf(tw, "  %s\t%s\tturn %d\t%s\n", size(f.Size), f.Name, f.Turn, clipLine(f.Label, 60))
	}
	_ = tw.Flush()
}

func timelineCost(cost float64, unknown bool) string {
	if unknown {
		return "cost not reported"
	}
	return fmt.Sprintf("$%.5f", cost)
}

func detail(e TimelineEvent) string {
	switch e.Kind {
	case "model":
		if e.Fixed > 0 {
			return fmt.Sprintf("%s in (%s fixed) → %s out   %s", comma(e.In), comma(e.Fixed), comma(e.Out), timelineCost(e.Cost, e.CostUnknown))
		}
		return fmt.Sprintf("%s in → %s out   %s", comma(e.In), comma(e.Out), timelineCost(e.Cost, e.CostUnknown))
	case "local":
		return fmt.Sprintf("%s out", size(e.Size))
	case "fold":
		return fmt.Sprintf("%s messages folded · %s summary", e.Text, size(e.Size))
	default:
		return fmt.Sprintf("%s out   %s", size(e.Size), clipLine(e.Args, 60))
	}
}
