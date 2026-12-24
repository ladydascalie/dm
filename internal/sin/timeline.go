package sin

import (
	"sort"
	"time"
)

// Timeline is the exported view of what Render draws: everything a timetable
// renderer needs and nothing that ties it to Stats' private fields. Durations
// stay time.Duration and times stay time.Time, so the renderer chooses the
// local format.
type Timeline struct {
	ID       string
	Models   []string
	Totals   TimelineTotals
	Failures []TimelineFailure
	Surface  TimelineSurface
	Turns    []TimelineTurn
	Tools    []TimelineTool
	Fills    []TimelineFill
}

// Totals is the session header's arithmetic.
type TimelineTotals struct {
	Turns      int
	ModelCalls int
	ToolCalls  int
	Locals     int
	Folds      int
	Wall       time.Duration
	// Active is the time spent inside turns, which the header prints as
	// "in turns". The gap while the operator reads is idle, not spent.
	Active      time.Duration
	ModelTime   time.Duration
	ToolTime    time.Duration
	In          int
	Out         int
	Cost        float64
	CostUnknown bool
}

// Failure is one fail record: when it happened, which part of the harness
// raised it, and what it said.
type TimelineFailure struct {
	At     time.Time
	Source string
	Text   string
}

// Surface is the fixed cost of the request shape: the tokens spent on the
// system prompt and tool schemas, summed over the calls that recorded their
// character split, and the transcript's share.
type TimelineSurface struct {
	Calls  int
	Fixed  int // tokens spent on the system prompt and tool schemas
	Sys    int // the system prompt's share of Fixed
	Tools  int // the tool schemas' share of Fixed
	Msg    int // tokens spent on the conversation
	Prompt int // all prompt tokens seen
}

// Turn is one prompt and what it spent.
type TimelineTurn struct {
	N           int
	Start       time.Time
	Dur         time.Duration
	Prompt      string
	Cost        float64
	CostUnknown bool
	// Trace is the turn's trace id, read off the records it wrote. Empty for a
	// turn that ran with no endpoint; a renderer prints no trace column then.
	Trace  string
	Events []TimelineEvent
}

// Event is one model call, tool call, local command or fold inside a turn.
type TimelineEvent struct {
	Kind string // model, tool, local, fold
	Name string
	// Offset is the event's position on the turn clock, measured from the
	// turn's start. It is never a duration.
	Offset      time.Duration
	Dur         time.Duration
	Args        string
	Text        string
	In          int
	Out         int
	Cost        float64
	CostUnknown bool
	Size        int
	Fixed       int
}

// Tool is one row of the tool table, largest output first.
type TimelineTool struct {
	Name  string
	Calls int
	Dur   time.Duration
	Size  int
}

// Fill is one row of the context block: an event that put bytes into the
// prompt, largest first. Label is the tool's arguments, or a local command's
// text.
type TimelineFill struct {
	Kind  string
	Name  string
	Turn  int
	Size  int
	Label string
}

// Timeline builds the exported view for a session id. It is a snapshot: the
// caller gets its own slices and may keep them.
func (s *Stats) Timeline(id string) Timeline {
	view := Timeline{
		ID:     id,
		Models: append([]string(nil), s.models...),
		Totals: TimelineTotals{
			Turns:       len(s.turns),
			ModelCalls:  s.modelCalls,
			Locals:      s.locals,
			Folds:       s.folds,
			Wall:        s.wall,
			In:          s.in,
			Out:         s.out,
			Cost:        s.cost,
			CostUnknown: s.costUnknown,
		},
		Surface: TimelineSurface{
			Calls:  s.surface.calls,
			Fixed:  s.surface.fixed,
			Sys:    s.surface.sys,
			Tools:  s.surface.tools,
			Msg:    s.surface.msg,
			Prompt: s.surface.prompt,
		},
	}
	for _, ts := range s.tools {
		view.Totals.ToolCalls += ts.calls
	}
	for _, f := range s.fails {
		view.Failures = append(view.Failures, TimelineFailure{At: f.at, Source: f.source, Text: f.text})
	}

	for _, ts := range s.turns {
		dur := ts.end.Sub(ts.start)
		view.Totals.Active += dur
		turn := TimelineTurn{
			N:           ts.n,
			Start:       ts.start,
			Dur:         dur,
			Prompt:      ts.prompt,
			Cost:        ts.cost,
			CostUnknown: ts.costUnknown,
			Trace:       ts.trace,
		}
		for _, e := range ts.events {
			switch e.kind {
			case "model":
				view.Totals.ModelTime += e.dur
			case "tool":
				view.Totals.ToolTime += e.dur
			}
			turn.Events = append(turn.Events, TimelineEvent{
				Kind:        e.kind,
				Name:        e.name,
				Offset:      e.at.Sub(ts.start),
				Dur:         e.dur,
				Args:        e.args,
				Text:        e.text,
				In:          e.in,
				Out:         e.out,
				Cost:        e.cost,
				CostUnknown: e.costUnknown,
				Size:        e.size,
				Fixed:       e.fixed,
			})
			if e.kind != "model" {
				label := e.args
				if e.kind == "local" {
					label = e.text
				}
				view.Fills = append(view.Fills, TimelineFill{Kind: e.kind, Name: e.name, Turn: ts.n, Size: e.size, Label: label})
			}
		}
		view.Turns = append(view.Turns, turn)
	}
	names := make([]string, 0, len(s.tools))
	for name := range s.tools {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return s.tools[names[i]].size > s.tools[names[j]].size })
	for _, name := range names {
		ts := s.tools[name]
		view.Tools = append(view.Tools, TimelineTool{Name: name, Calls: ts.calls, Dur: ts.dur, Size: ts.size})
	}

	sort.Slice(view.Fills, func(i, j int) bool { return view.Fills[i].Size > view.Fills[j].Size })
	if len(view.Fills) > 5 {
		view.Fills = view.Fills[:5]
	}
	return view
}
