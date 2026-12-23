package webui

// The sin harness keeps its own log: one JSONL record per line, each with a
// kind, a sequence and a timestamp, under its own state tree rather than pi's.
// A pane reports whichever file its agent writes, so the reader sniffs the
// first record and parses that format. The page is the same either way: turns
// of steps.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"dm/internal/prose"
)

// sinRecord is one line of sin's log. Only the kinds the viewer draws carry
// fields here; the rest (gate, cmd, file, compact, tool-load, session, pane)
// parse and are skipped, because they say what the harness did rather than what
// the operator read.
type sinRecord struct {
	Kind  string      `json:"kind"`
	TS    string      `json:"ts"`
	Msg   *sinMessage `json:"msg"`
	Input string      `json:"input"`
	Note  string      `json:"note"`
	Body  string      `json:"body"`
	Usage *sinUsage   `json:"usage"`
	Model string      `json:"model"`
}

// sinMessage is one turn of sin's conversation, in the provider's shape.
type sinMessage struct {
	Role       string    `json:"role"`
	Content    string    `json:"content"`
	ToolCalls  []sinCall `json:"tool_calls"`
	ToolCallID string    `json:"tool_call_id"`
}

// sinCall is one tool call the model asked for, with its arguments still the
// JSON text the model wrote.
type sinCall struct {
	ID       string      `json:"id"`
	Function sinFunction `json:"function"`
}

// sinFunction is the name and the raw arguments of one call.
type sinFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// sinUsage is what the provider measured for one call.
type sinUsage struct {
	Cost float64 `json:"cost"`
}

// parseLog reads one pane's session in whichever format its agent writes.
func parseLog(b []byte) (string, []sessionTurn, error) {
	if sinLog(b) {
		return parseSinSession(b)
	}
	return parseSession(b)
}

// sinLog reports whether the first record belongs to sin. sin writes a kind and
// no type; pi writes a type and no kind. A file whose first record is not JSON
// at all is left to the pi parser, which refuses what is not JSONL and names the
// line.
func sinLog(b []byte) bool {
	for _, line := range bytes.Split(b, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var probe struct {
			Kind string `json:"kind"`
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &probe) != nil {
			return false
		}
		return probe.Kind != "" && probe.Type == ""
	}
	return false
}

// parseSinSession reads sin's log into the tail of its turns. The rules the pi
// reader pins apply here too: a trailing line that is not complete JSON is a
// poll that landed in the middle of an append, so it is dropped and the turns
// before it stand; a line that fails anywhere else is corruption.
//
// sin's log names no session id, so the id is empty: the pane reported the file,
// and its name is the id.
func parseSinSession(b []byte) (string, []sessionTurn, error) {
	var turns []sessionTurn
	lines := bytes.Split(b, []byte("\n"))
	for i, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var r sinRecord
		if err := json.Unmarshal(line, &r); err != nil {
			if i == len(lines)-1 {
				break
			}
			return "", nil, fmt.Errorf("%w: line %d", errBadSession, i+1)
		}
		switch r.Kind {
		case "msg":
			if r.Msg == nil {
				continue
			}
			switch r.Msg.Role {
			case "user":
				turns = append(turns, newSinTurn(r))
			case "assistant":
				if len(turns) == 0 {
					continue
				}
				turns[len(turns)-1].addSinAssistant(r.Msg)
			case "tool":
				if len(turns) == 0 {
					continue
				}
				turns[len(turns)-1].addSinResult(r.Msg)
			}
		case "think":
			if len(turns) == 0 || strings.TrimSpace(r.Body) == "" {
				continue
			}
			thought, more := cutBody(r.Body)
			turns[len(turns)-1].Steps = append(turns[len(turns)-1].Steps, sessionStep{
				Kind: "thinking",
				Text: thought,
				HTML: prose.HTML(thought),
				More: more,
			})
		case "usage":
			if len(turns) == 0 {
				continue
			}
			t := &turns[len(turns)-1]
			if r.Usage != nil {
				t.Summary.Cost += r.Usage.Cost
			}
			if r.Model != "" {
				t.Summary.Model = r.Model
			}
		case "abort":
			// The operator stopped the turn at the keyboard. The page says so in
			// prose, and keeps the message the model reads out of it: that line
			// is written for the model, not for the operator.
			if len(turns) == 0 {
				continue
			}
			text := strings.TrimSpace(r.Note)
			if text == "" {
				continue
			}
			turns[len(turns)-1].Steps = append(turns[len(turns)-1].Steps, sessionStep{
				Kind: "text",
				Text: text,
				HTML: prose.HTML(text),
			})
		case "fail":
			// A failed turn wrote one record naming the source. It paints as
			// prose, because the operator reads why the turn stopped, not a
			// tool call that never happened.
			if len(turns) == 0 {
				continue
			}
			text := strings.TrimSpace(r.Body)
			if r.Note != "" {
				text = r.Note + ": " + text
			}
			if text == "" {
				continue
			}
			turns[len(turns)-1].Steps = append(turns[len(turns)-1].Steps, sessionStep{
				Kind: "text",
				Text: text,
				HTML: prose.HTML(text),
			})
		}
	}
	if len(turns) > sessionTail {
		turns = turns[len(turns)-sessionTail:]
	}
	if len(turns) > 0 {
		turns[len(turns)-1].finish()
	}
	return "", turns, nil
}

// newSinTurn opens a turn at a user message. The ask is the line the operator
// typed when the log kept one, because a skill sends its expanded instructions
// as the content.
func newSinTurn(r sinRecord) sessionTurn {
	ask := r.Input
	if ask == "" && r.Msg != nil {
		ask = r.Msg.Content
	}
	return sessionTurn{
		At:      r.TS,
		Ask:     ask,
		AskHTML: prose.HTML(ask),
		Steps:   []sessionStep{},
		calls:   map[string]int{},
	}
}

// addSinAssistant turns one assistant message into steps: its prose, then one
// tool step per call. sin writes the reasoning in its own record before this
// one, so the thought is already ahead of the words.
func (t *sessionTurn) addSinAssistant(m *sinMessage) {
	if strings.TrimSpace(m.Content) != "" {
		t.Steps = append(t.Steps, sessionStep{
			Kind: "text",
			Text: m.Content,
			HTML: prose.HTML(m.Content),
		})
	}
	for _, c := range m.ToolCalls {
		args := json.RawMessage(c.Function.Arguments)
		step := sessionStep{
			Kind:    "tool",
			Tool:    c.Function.Name,
			Summary: toolSummary(c.Function.Name, args),
		}
		step.Args, step.ArgsMore = prettyArgs(args)
		t.calls[c.ID] = len(t.Steps)
		t.Steps = append(t.Steps, step)
		t.Summary.Calls++
	}
}

// addSinResult hangs one tool result on the step its call made. sin's tools
// report a failure as the text they return, so the step's ok flag comes from the
// same text the reader sees: a bash exit line, or the error prefix every tool
// uses.
func (t *sessionTurn) addSinResult(m *sinMessage) {
	at, ok := t.calls[m.ToolCallID]
	if !ok {
		return
	}
	st := &t.Steps[at]
	good := true
	if st.Tool == "bash" {
		exit := 0
		if n, found := exitFromText(m.Content); found {
			exit = n
		}
		st.Exit = &exit
		good = exit == 0
	} else if strings.HasPrefix(m.Content, "error:") {
		good = false
	}
	st.OK = &good
	if !good {
		t.Summary.Errors++
	}
	st.Output, st.More = cutBody(m.Content)
}
