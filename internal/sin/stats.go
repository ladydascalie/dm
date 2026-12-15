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
	models     []string
	turns      []*turnStats
	tools      map[string]*toolStats
	in         int
	out        int
	cost       float64
	first      time.Time
	wall       time.Duration
	modelCalls int
	locals     int
	surface    surface
	folds      int
	fails      []failure
}

type turnStats struct {
	n      int
	start  time.Time
	end    time.Time
	prompt string
	events []*event
	in     int
	out    int
	cost   float64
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
	kind  string // model, tool, local
	name  string
	at    time.Time
	dur   time.Duration
	args  string
	text  string
	in    int
	out   int
	cost  float64
	size  int
	fixed int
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
				lastModel.fixed = fixed
			}
			if cur != nil {
				cur.in += r.Usage.PromptTokens
				cur.out += r.Usage.CompletionTokens
				cur.cost += r.Usage.Cost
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

// Render writes the timetable for a session id.
func (s *Stats) Render(w io.Writer, id string) {
	fmt.Fprintf(w, "session %s", id)
	if len(s.models) > 0 {
		fmt.Fprintf(w, "  ·  %s", strings.Join(s.models, ", "))
	}
	fmt.Fprintln(w)

	calls := 0
	for _, t := range s.tools {
		calls += t.calls
	}
	fmt.Fprintf(w, "%s · %s · %s · %s local",
		plural(len(s.turns), "turn"), plural(s.modelCalls, "model call"),
		plural(calls, "tool call"), comma(s.locals))
	if s.folds > 0 {
		fmt.Fprintf(w, " · %s", plural(s.folds, "fold"))
	}
	fmt.Fprintln(w)

	var modelDur, toolDur, active time.Duration
	for _, t := range s.turns {
		active += t.end.Sub(t.start)
		for _, e := range t.events {
			switch e.kind {
			case "model":
				modelDur += e.dur
			case "tool":
				toolDur += e.dur
			}
		}
	}
	fmt.Fprintf(w, "wall %s · %s in turns · model %s · tools %s\n",
		dur(s.wall), dur(active), dur(modelDur), dur(toolDur))
	fmt.Fprintf(w, "%s in / %s out · $%.5f\n", comma(s.in), comma(s.out), s.cost)

	// A failure is the one thing a reader needs without the log: the count so
	// the shape is plain, and the last three so the cause is too.
	if len(s.fails) > 0 {
		fmt.Fprintf(w, "\n%s\n", plural(len(s.fails), "failure"))
		shown := s.fails
		if len(shown) > 3 {
			shown = shown[len(shown)-3:]
		}
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, f := range shown {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n",
				f.at.Local().Format("15:04:05"), f.source, clipLine(f.text, 96))
		}
		_ = tw.Flush()
	}

	if s.surface.calls > 0 {
		fmt.Fprintln(w, "\nsurface")
		fixed := s.surface.fixed / s.surface.calls
		share := 0
		if s.surface.prompt > 0 {
			share = s.surface.fixed * 100 / s.surface.prompt
		}
		fmt.Fprintf(w, "  fixed per call  ~%s tok    %d%% of all input\n", comma(fixed), share)
		fmt.Fprintf(w, "    system        ~%s tok\n", comma(s.surface.sys/s.surface.calls))
		fmt.Fprintf(w, "    tools         ~%s tok\n", comma(s.surface.tools/s.surface.calls))
		fmt.Fprintf(w, "  transcript      ~%s tok per call, on average\n", comma(s.surface.msg/s.surface.calls))
	}

	if len(s.turns) == 0 {
		return
	}

	var longest time.Duration
	for _, t := range s.turns {
		for _, e := range t.events {
			longest = max(longest, e.dur)
		}
	}

	fmt.Fprintln(w, "\ntimetable")
	for _, t := range s.turns {
		// A traced turn names its trace, all 32 hex characters, so a row pastes
		// into a backend's search. An untraced turn prints no column at all,
		// which is the same rule the model row follows for a log that names no
		// model.
		line := fmt.Sprintf("turn %d · %s · %s · $%.5f",
			t.n, t.start.Local().Format("15:04:05"), dur(t.end.Sub(t.start)), t.cost)
		if t.trace != "" {
			line += " · trace " + t.trace
		}
		fmt.Fprintf(w, "\n%s\n", line)
		if t.prompt != "" {
			fmt.Fprintf(w, "  \"%s\"\n", clipLine(t.prompt, 96))
		}
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, e := range t.events {
			label := e.name
			if e.kind == "local" {
				label = "! " + clipLine(e.text, 40)
			}
			fmt.Fprintf(tw, "  +%s\t%s\t%s\t%s\t%s\n",
				offset(e.at.Sub(t.start)), label, dur(e.dur), bar(e.dur, longest, 10), detail(e))
		}
		_ = tw.Flush()
	}

	if len(s.tools) > 0 {
		fmt.Fprintln(w, "\ntools")
		names := make([]string, 0, len(s.tools))
		for name := range s.tools {
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool { return s.tools[names[i]].size > s.tools[names[j]].size })
		tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
		for _, name := range names {
			t := s.tools[name]
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s out\n", name, plural(t.calls, "call"), dur(t.dur), size(t.size))
		}
		_ = tw.Flush()
	}

	// The context block answers the cost question the totals cannot: which tool
	// actually filled the prompt.
	type fill struct {
		kind  string
		name  string
		turn  int
		size  int
		label string
	}
	var fills []fill
	for _, t := range s.turns {
		for _, e := range t.events {
			if e.kind == "model" {
				continue
			}
			label := e.args
			if e.kind == "local" {
				label = e.text
			}
			fills = append(fills, fill{kind: e.kind, name: e.name, turn: t.n, size: e.size, label: clipLine(label, 60)})
		}
	}
	if len(fills) == 0 {
		return
	}
	sort.Slice(fills, func(i, j int) bool { return fills[i].size > fills[j].size })
	if len(fills) > 5 {
		fills = fills[:5]
	}

	fmt.Fprintln(w, "\ncontext")
	tw := tabwriter.NewWriter(w, 2, 0, 2, ' ', 0)
	for _, f := range fills {
		fmt.Fprintf(tw, "  %s\t%s\tturn %d\t%s\n", size(f.size), f.name, f.turn, f.label)
	}
	_ = tw.Flush()
}

func detail(e *event) string {
	switch e.kind {
	case "model":
		if e.fixed > 0 {
			return fmt.Sprintf("%s in (%s fixed) → %s out   $%.5f", comma(e.in), comma(e.fixed), comma(e.out), e.cost)
		}
		return fmt.Sprintf("%s in → %s out   $%.5f", comma(e.in), comma(e.out), e.cost)
	case "local":
		return fmt.Sprintf("%s out", size(e.size))
	case "fold":
		return fmt.Sprintf("%s messages folded · %s summary", e.text, size(e.size))
	default:
		return fmt.Sprintf("%s out   %s", size(e.size), clipLine(e.args, 60))
	}
}
