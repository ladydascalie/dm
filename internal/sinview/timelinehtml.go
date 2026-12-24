package sinview

// The browser view of one session's timetable: a self contained HTML page that
// an operator opens from /timeline. It reads the exported sin.Timeline, so it
// draws the same facts the TUI panel draws and cannot reach into the session
// state.
//
// The page is a record: it is deterministic from the log, with no clock call,
// no random id and no timestamp of rendering, because the live mode re-writes
// the same path and the browser re-reads it through a meta refresh. Nothing but
// what the log says changed may change between two renders.

import (
	"bytes"
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"dm/internal/sin"
)

// timelinePage is the template's whole data: every string is formatted here,
// so the template only lays the page out and a test can read the shape without
// parsing markup.
type timelinePage struct {
	Session  string
	Models   string
	Totals   string
	Spend    string
	Tokens   string
	Surface  *timelineSurface
	Failures string
	Fails    []timelineFailure
	Turns    []timelineTurn
	Tools    []timelineTool
	Fills    []timelineFill
	Longest  string
	// Refresh is whether the page reloads itself. A paused page omits the meta
	// refresh, so the browser holds the document still and an opened <details>
	// stays open.
	Refresh bool
}

type timelineSurface struct {
	Fixed      string
	Sys        string
	Tools      string
	Transcript string
}

type timelineFailure struct {
	At     string
	Source string
	Text   timelineCell
}

// timelineCell is one line of text the page shows clipped, with the rest of it
// one click away. Head is what the row shows. Full is the whole text when the
// head is a clip of it, and empty when the head is all there is, so a short
// value carries no expander.
type timelineCell struct {
	Head string
	Full string
}

// Title is the text a hover shows: the whole thing, whether or not it is clipped.
func (c timelineCell) Title() string {
	if c.Full != "" {
		return c.Full
	}
	return c.Head
}

type timelineTurn struct {
	N      int
	When   string
	Dur    string
	Cost   string
	Trace  string
	Prompt timelineCell
	Events []timelineEvent
}

type timelineEvent struct {
	Kind   string
	Name   string
	Offset string
	Dur    string
	// Width is the bar's inline width, empty for an event that took no time.
	Width  template.CSS
	Detail timelineCell
}

type timelineTool struct {
	Name  string
	Calls string
	Dur   string
	Out   string
}

type timelineFill struct {
	Size  string
	Name  string
	Turn  string
	Label timelineCell
}

// timelineHTML renders one timetable as the whole page.
func timelineHTML(v sin.Timeline) ([]byte, error) {
	return renderTimelinePage(v, true)
}

// renderTimelinePage renders the page with or without the meta refresh. The
// refresh element is the only difference between a page that follows a running
// turn and one the operator paused: same timetable bytes, same everything else,
// so pausing cannot change what a reader sees.
func renderTimelinePage(v sin.Timeline, refresh bool) ([]byte, error) {
	var b bytes.Buffer
	page := newTimelinePage(v)
	page.Refresh = refresh
	if err := timelineTmpl.Execute(&b, page); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// newTimelinePage formats the timetable for the template.
func newTimelinePage(v sin.Timeline) timelinePage {
	p := timelinePage{
		Session: v.ID,
		Models:  strings.Join(v.Models, ", "),
		Totals: timelinePlural(v.Totals.Turns, "turn") + " · " +
			timelinePlural(v.Totals.ModelCalls, "model call") + " · " +
			timelinePlural(v.Totals.ToolCalls, "tool call") + " · " +
			timelineComma(v.Totals.Locals) + " local",
		Spend: fmt.Sprintf("wall %s · %s in turns · model %s · tools %s",
			timelineDur(v.Totals.Wall), timelineDur(v.Totals.Active),
			timelineDur(v.Totals.ModelTime), timelineDur(v.Totals.ToolTime)),
		Tokens: fmt.Sprintf("%s in / %s out · %s",
			timelineComma(v.Totals.In), timelineComma(v.Totals.Out), timelineCostLabel(v.Totals.Cost, v.Totals.CostUnknown)),
	}
	if v.Totals.Folds > 0 {
		p.Totals += " · " + timelinePlural(v.Totals.Folds, "fold")
	}

	if v.Surface.Calls > 0 {
		calls := v.Surface.Calls
		share := 0
		if v.Surface.Prompt > 0 {
			share = v.Surface.Fixed * 100 / v.Surface.Prompt
		}
		p.Surface = &timelineSurface{
			Fixed:      fmt.Sprintf("~%s tok    %d%% of all input", timelineComma(v.Surface.Fixed/calls), share),
			Sys:        fmt.Sprintf("~%s tok", timelineComma(v.Surface.Sys/calls)),
			Tools:      fmt.Sprintf("~%s tok", timelineComma(v.Surface.Tools/calls)),
			Transcript: fmt.Sprintf("~%s tok per call, on average", timelineComma(v.Surface.Msg/calls)),
		}
	}

	if len(v.Failures) > 0 {
		p.Failures = timelinePlural(len(v.Failures), "failure")
		shown := v.Failures
		if len(shown) > 3 {
			shown = shown[len(shown)-3:]
		}
		for _, f := range shown {
			p.Fails = append(p.Fails, timelineFailure{
				At:     timelineAt(f.At),
				Source: f.Source,
				Text:   timelineSplit(f.Text, timelineFailHead),
			})
		}
	}

	var longest time.Duration
	for _, t := range v.Turns {
		for _, e := range t.Events {
			longest = max(longest, e.Dur)
		}
	}
	p.Longest = timelineDur(longest)

	for _, t := range v.Turns {
		turn := timelineTurn{
			N:      t.N,
			When:   timelineAt(t.Start),
			Dur:    timelineDur(t.Dur),
			Cost:   timelineCostLabel(t.Cost, t.CostUnknown),
			Trace:  t.Trace,
			Prompt: timelineSplit(t.Prompt, timelinePromptHead),
		}
		for _, e := range t.Events {
			turn.Events = append(turn.Events, timelineEvent{
				Kind:   e.Kind,
				Name:   timelineLabel(e),
				Offset: timelineOffset(e.Offset),
				Dur:    timelineDur(e.Dur),
				Width:  timelineWidth(e.Dur, longest),
				Detail: timelineSplit(timelineDetail(e), timelineDetailHead),
			})
		}
		p.Turns = append(p.Turns, turn)
	}

	tools := append([]sin.TimelineTool(nil), v.Tools...)
	// The tool table is largest output first. Name breaks a tie, so two tools
	// of the same size land in one order on every render.
	sort.SliceStable(tools, func(i, j int) bool {
		if tools[i].Size != tools[j].Size {
			return tools[i].Size > tools[j].Size
		}
		return tools[i].Name < tools[j].Name
	})
	for _, t := range tools {
		p.Tools = append(p.Tools, timelineTool{
			Name:  t.Name,
			Calls: timelinePlural(t.Calls, "call"),
			Dur:   timelineDur(t.Dur),
			Out:   sizeBytes(t.Size),
		})
	}

	fills := append([]sin.TimelineFill(nil), v.Fills...)
	// Largest first, with the row's own identity breaking a tie for the same
	// reason the tool table does.
	sort.SliceStable(fills, func(i, j int) bool {
		if fills[i].Size != fills[j].Size {
			return fills[i].Size > fills[j].Size
		}
		if fills[i].Turn != fills[j].Turn {
			return fills[i].Turn < fills[j].Turn
		}
		if fills[i].Name != fills[j].Name {
			return fills[i].Name < fills[j].Name
		}
		return fills[i].Label < fills[j].Label
	})
	for _, f := range fills {
		p.Fills = append(p.Fills, timelineFill{
			Size:  sizeBytes(f.Size),
			Name:  f.Name,
			Turn:  fmt.Sprintf("turn %d", f.Turn),
			Label: timelineSplit(f.Label, timelineLabelHead),
		})
	}
	return p
}

// How much of a value the page shows on one line. The head keeps the useful
// part, which for a tool call is its size and the start of the argument, so a
// row stays one row however long the argument runs. The whole of it stays one
// click away, and a hover shows it without a click.
const (
	timelineDetailHead = 80
	timelinePromptHead = 120
	timelineFailHead   = 96
	timelineLabelHead  = 60
)

// timelineSplit cuts text to a one-line head, keeping the whole of it for the
// expander when there is more. The cut never splits a character.
func timelineSplit(text string, head int) timelineCell {
	if len(text) <= head {
		return timelineCell{Head: text}
	}
	cut := head
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return timelineCell{Head: text[:cut] + "…", Full: text}
}

// timelineLabel is the row's name: a tool's own, "model", "fold", and for a
// local command the shell's "!" in front of the line it ran.
func timelineLabel(e sin.TimelineEvent) string {
	if e.Kind == "local" {
		return "! " + e.Text
	}
	return e.Name
}

// timelineDetail is the event's last column, in the words the TUI panel uses:
// tokens in and out with the fixed part for a model call, size and arguments
// for a tool.
func timelineCostLabel(cost float64, unknown bool) string {
	if unknown {
		return "cost not reported"
	}
	return fmt.Sprintf("$%.5f", cost)
}

func timelineDetail(e sin.TimelineEvent) string {
	switch e.Kind {
	case "model":
		if e.Fixed > 0 {
			return fmt.Sprintf("%s in (%s fixed) → %s out   %s",
				timelineComma(e.In), timelineComma(e.Fixed), timelineComma(e.Out), timelineCostLabel(e.Cost, e.CostUnknown))
		}
		return fmt.Sprintf("%s in → %s out   %s",
			timelineComma(e.In), timelineComma(e.Out), timelineCostLabel(e.Cost, e.CostUnknown))
	case "local":
		return fmt.Sprintf("%s out", sizeBytes(e.Size))
	case "fold":
		return fmt.Sprintf("%s messages folded · %s summary", e.Text, sizeBytes(e.Size))
	default:
		return fmt.Sprintf("%s out   %s", sizeBytes(e.Size), e.Args)
	}
}

// timelineWidth is the bar's share of the longest event in the session. An
// event that took no time gets no bar.
func timelineWidth(d, longest time.Duration) template.CSS {
	if d <= 0 || longest <= 0 {
		return ""
	}
	pct := float64(d) / float64(longest) * 100
	if pct > 100 {
		pct = 100
	}
	return template.CSS(fmt.Sprintf("width:%.1f%%", pct))
}

// timelineAt is a time as a reader reads it. The timeline carries parsed times,
// so a stamp the log never wrote is the zero time, which prints empty rather
// than a time the log did not say: a page is a record, not a validator.
func timelineAt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// timelineDur is a duration in the panel's own units.
func timelineDur(d time.Duration) string {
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

// timelineOffset is a position on the turn clock, never a duration.
func timelineOffset(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func timelinePlural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%s %ss", timelineComma(n), word)
}

func timelineComma(n int) string {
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

var timelineTmpl = template.Must(template.New("timeline").Parse(timelineCellTmpl + timelineHTMLText))

// timelineCellTmpl is the one shape a clipped value takes: the head on one line
// with the whole text on its title, and the whole text in a <pre> under a
// <details> so a click opens it with no script. A value with nothing clipped away
// is just the head.
const timelineCellTmpl = `{{define "cell"}}{{if .Full}}<details class="more"><summary title="{{.Full}}">{{.Head}}</summary><pre title="{{.Full}}">{{.Full}}</pre></details>{{else}}<span title="{{.Head}}">{{.Head}}</span>{{end}}{{end}}`

// timelineHTMLText is the page. Every value goes through the template, so a
// prompt, a tool argument or a trace id cannot carry markup into the document.
// Nothing is fetched: no stylesheet, no script, no font. The waterfall is
// markup and CSS, so the page reads the same with JavaScript off.
const timelineHTMLText = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="1">
{{end}}<title>{{.Session}} · timetable</title>
<style>
:root {
  --ground: #131313;
  --ink: #d6d6d6;
  --dim: #9a9a9a;
  --rule: #333333;
  --track: #242424;
  --bar: #4f9cf0;
  --warn: #e06c75;
}
@media (prefers-color-scheme: light) {
  :root {
    --ground: #fbfaf6;
    --ink: #1c1c1c;
    --dim: #5a5a5a;
    --rule: #d9d5cb;
    --track: #e8e5dd;
    --bar: #1f5fbf;
    --warn: #a3271f;
  }
}
* { box-sizing: border-box; }
html { background: var(--ground); }
body {
  margin: 0 auto; padding: 24px 20px 64px; max-width: 90rem;
  color: var(--ink); background: var(--ground);
  font: 400 14px/1.55 ui-monospace, "SFMono-Regular", Menlo, Consolas, "DejaVu Sans Mono", monospace;
}
h1 { margin: 0 0 4px; font-size: 20px; letter-spacing: 0.02em; }
h2 { margin: 28px 0 6px; font-size: 12px; font-weight: 700; text-transform: uppercase; letter-spacing: 0.12em; color: var(--dim); }
p { margin: 4px 0; }
code { font: inherit; }
.line { margin: 2px 0; }
.meta { color: var(--dim); }
.meta .val { color: var(--ink); }
dl.kv { display: grid; grid-template-columns: max-content 1fr; gap: 2px 18px; margin: 6px 0 10px; }
dl.kv dt { color: var(--dim); }
dl.kv dd { margin: 0; }
table { border-collapse: collapse; width: 100%; }
th { text-align: left; font-weight: 400; font-size: 11px; text-transform: uppercase; letter-spacing: 0.08em; color: var(--dim); padding: 3px 12px 3px 0; border-bottom: 1px solid var(--rule); }
td { padding: 3px 12px 3px 0; border-bottom: 1px solid var(--rule); vertical-align: top; overflow-wrap: anywhere; }
td.when, td.num { color: var(--dim); font-variant-numeric: tabular-nums; }
.turn { margin: 22px 0 0; }
.turn-head { display: flex; flex-wrap: wrap; gap: 0 8px; margin: 0; }
.turn-head .n { font-weight: 700; }
.turn-head .sep, .turn-head .when { color: var(--dim); }
.prompt { margin: 4px 0 10px; color: var(--dim); overflow-wrap: anywhere; }
.prompt .q { color: var(--dim); }
td.clip { overflow-wrap: anywhere; }
table.wf { table-layout: fixed; margin: 4px 0 6px; }
table.wf col.off { width: 7ch; }
table.wf col.name { width: 20ch; }
table.wf col.dur { width: 8ch; }
table.wf col.detail { width: 34%; }
table.wf td { vertical-align: middle; }
table.wf td.off, table.wf td.dur { color: var(--dim); font-variant-numeric: tabular-nums; }
table.wf td.name { overflow-wrap: anywhere; }
/* One row is one line: the head is clipped by timelineSplit, and wrap is off so
   nothing can grow the row back. The whole value opens in place below it. */
table.wf td.detail { max-width: 34vw; overflow-wrap: anywhere; }
.more > summary { cursor: pointer; list-style: none; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.more > summary::-webkit-details-marker { display: none; }
.more > summary::after { content: " …"; color: var(--dim); }
.more[open] > summary::after { content: ""; }
.more > pre { margin: 4px 0 0; padding: 6px 8px; max-width: 100%; max-height: 18em; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; background: var(--track); border-left: 2px solid var(--bar); }
.track { display: block; height: 12px; background: var(--track); border-radius: 1px; }
.bar { display: block; height: 12px; background: var(--bar); border-radius: 1px; min-width: 2px; }
.warn { color: var(--warn); }
</style>
</head>
<body>
<header>
<h1>timetable</h1>
<p class="meta">session <span class="val">{{.Session}}</span>{{if .Models}} · {{.Models}}{{end}}</p>
<p class="line">{{.Totals}}</p>
<p class="meta">{{.Spend}}</p>
<p class="line">{{.Tokens}}</p>
</header>
<main>
{{- if .Surface}}
<section>
<h2>surface</h2>
<dl class="kv">
<dt>fixed per call</dt><dd>{{.Surface.Fixed}}</dd>
<dt>system</dt><dd>{{.Surface.Sys}}</dd>
<dt>tools</dt><dd>{{.Surface.Tools}}</dd>
<dt>transcript</dt><dd>{{.Surface.Transcript}}</dd>
</dl>
</section>
{{- end}}
{{- if .Fails}}
<section>
<h2>{{.Failures}}</h2>
<table>
<thead><tr><th>when</th><th>source</th><th>text</th></tr></thead>
<tbody>
{{- range .Fails}}
<tr><td class="when">{{.At}}</td><td class="warn">{{.Source}}</td><td class="clip">{{template "cell" .Text}}</td></tr>
{{- end}}
</tbody>
</table>
</section>
{{- end}}
{{- if .Turns}}
<section>
<h2>timetable</h2>
{{- range .Turns}}
<div class="turn">
<p class="turn-head"><span class="n">turn {{.N}}</span><span class="sep">·</span><span class="when">{{.When}}</span><span class="sep">·</span><span class="dur">{{.Dur}}</span><span class="sep">·</span><span class="cost">{{.Cost}}</span>{{if .Trace}}<span class="sep">·</span><span class="tid">trace <code>{{.Trace}}</code></span>{{end}}</p>
{{- if .Prompt}}
<p class="prompt"><span class="q">"</span>{{template "cell" .Prompt}}<span class="q">"</span></p>
{{- end}}
{{- if .Events}}
<table class="wf">
<colgroup><col class="off"><col class="name"><col class="dur"><col class="barcol"><col class="detail"></colgroup>
<thead><tr><th>offset</th><th>event</th><th>dur</th><th>waterfall</th><th>detail</th></tr></thead>
<tbody>
{{- range .Events}}
<tr>
<td class="off">+{{.Offset}}</td>
<td class="name">{{.Name}}</td>
<td class="dur">{{.Dur}}</td>
<td><span class="track">{{if .Width}}<span class="bar" style="{{.Width}}"></span>{{end}}</span></td>
<td class="detail">{{template "cell" .Detail}}</td>
</tr>
{{- end}}
</tbody>
</table>
{{- end}}
</div>
{{- end}}
</section>
{{- end}}
{{- if .Tools}}
<section>
<h2>tools</h2>
<table>
<thead><tr><th>tool</th><th>calls</th><th>time</th><th>output</th></tr></thead>
<tbody>
{{- range .Tools}}
<tr><td>{{.Name}}</td><td class="num">{{.Calls}}</td><td class="num">{{.Dur}}</td><td class="num">{{.Out}}</td></tr>
{{- end}}
</tbody>
</table>
</section>
{{- end}}
{{- if .Fills}}
<section>
<h2>context</h2>
<table>
<thead><tr><th>size</th><th>event</th><th>turn</th><th>what it held</th></tr></thead>
<tbody>
{{- range .Fills}}
<tr><td class="num">{{.Size}}</td><td>{{.Name}}</td><td class="when">{{.Turn}}</td><td class="clip">{{template "cell" .Label}}</td></tr>
{{- end}}
</tbody>
</table>
</section>
{{- end}}
</main>
</body>
</html>
`
