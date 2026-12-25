package sin

import (
	"encoding/json"
	"os"
	"strings"
)

// lastLineTailBytes is how much of a log's tail LastTranscriptLine reads before
// it falls back to the whole file. Ten turns fit in it, so a poll reads a few
// dozen KiB instead of a whole conversation.
const lastLineTailBytes = 64 << 10

// lastLineArgKeys is the order LastTranscriptLine reads a call's arguments in:
// the field that best names what the tool is doing, the command first.
var lastLineArgKeys = []string{"command", "path", "url", "query", "pattern", "name", "prompt"}

// LastTranscriptLine is the newest transcript line of a sin session log, as one
// plain line, and "" when the log has none.
//
// It reads the log's tail with ReadSessionTail first and the whole file only
// when the tail yields no candidate, so a poll never reads a 50 MB
// conversation. It walks the records newest first and returns the first one the
// transcript would paint, reduced to one line: a message's text, a tool call as
// its name and argument, or the dim line of a cmd, fail, abort, gate or sweep.
// A think, usage, route, tool-load or tool result record paints no row and is
// skipped, so the line is what a reader would see at the bottom of the
// transcript.
//
// A missing or unreadable file, or a log holding no such record, gives "". The
// result never holds a newline, and the call never panics on a torn log.
func LastTranscriptLine(path string) string {
	if line := lastTranscriptLineIn(ReadSessionTail(path, lastLineTailBytes)); line != "" {
		return line
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return lastTranscriptLineIn(parseRecords(b))
}

// lastTranscriptLineIn walks records newest first and returns the first line
// they paint, or "" when none does. The tail read and the full read share it,
// so a line found in one is what the other would say.
func lastTranscriptLineIn(recs []Record) string {
	for i := len(recs) - 1; i >= 0; i-- {
		if line := transcriptLine(recs[i]); line != "" {
			return line
		}
	}
	return ""
}

// transcriptLine is the one line a record paints in the transcript, or "" when
// it paints none. A record whose text is blank paints nothing and is skipped,
// so a blank message never hides the turn that produced it.
func transcriptLine(r Record) string {
	switch r.Kind {
	case "msg":
		if r.Msg == nil {
			return ""
		}
		switch r.Msg.Role {
		case "assistant":
			if strings.TrimSpace(r.Msg.Content) != "" {
				return reduceLine(r.Msg.Content)
			}
			if n := len(r.Msg.ToolCalls); n > 0 {
				return reduceLine(toolCallLine(r.Msg.ToolCalls[n-1]))
			}
		case "user":
			if r.Input != "" {
				return reduceLine(r.Input)
			}
			return reduceLine(r.Msg.Content)
		}
		// A tool result belongs to its call block and a system message paints
		// no row, so neither is a transcript line.
		return ""
	case "cmd":
		return reduceLine("!" + r.Note)
	case "fail":
		return reduceLine("fail: " + r.Note)
	case "abort":
		if r.Note == "" {
			return reduceLine("turn aborted")
		}
		return reduceLine(r.Note)
	case "gate":
		return reduceLine("gate: " + r.Note)
	case "sweep":
		return reduceLine("sweep: " + r.Note)
	}
	return ""
}

// toolCallLine is one tool call as its name and the argument that best names
// its work, and the name alone when the arguments carry none of the known
// fields.
func toolCallLine(call ToolCall) string {
	arg := toolCallArg(call.Function.Arguments)
	if arg == "" {
		return call.Function.Name
	}
	return call.Function.Name + " " + arg
}

// toolCallArg is the first non-empty string field of a call's JSON arguments
// among lastLineArgKeys. Arguments that do not parse carry no known field, so
// the call shows its name alone rather than a fragment of JSON.
func toolCallArg(arguments string) string {
	if strings.TrimSpace(arguments) == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil {
		return ""
	}
	for _, key := range lastLineArgKeys {
		if s, ok := fields[key].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// reduceLine is a value as one plain line: the first non-blank line of it, with
// every run of whitespace collapsed to one space. It is why a caller never has
// to check the result for a newline.
func reduceLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		return strings.Join(strings.Fields(l), " ")
	}
	return ""
}
