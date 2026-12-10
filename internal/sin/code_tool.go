package sin

// The script door: one async JS script per call, run in the session's bridge
// with a small sandbox. The value the script returns and everything it printed
// are the result, capped like any other tool's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// codeOutputCap is what one script may put in the model's context, the same cap
// the run door uses: one script prints one value.
const codeOutputCap = 8 * 1024

// codeTimeout bounds one script. It is a variable so a test can shorten it.
var codeTimeout = 60 * time.Second

// codeTimeoutCap is the longest a script may name. A script is a job, not a
// session: work that outlives the turn belongs in a pane, which background on
// bash hands back.
const codeTimeoutCap = 10 * time.Minute

// addCode registers the script door. A host that owns no pane has no bridge, so
// the tool is absent rather than broken.
func (r *registry) addCode() {
	if r.code == nil {
		return
	}
	r.add("code", "The script door: codemode. One async JS script per call. "+
		"tools.<name>(args) calls any tool, and Promise.all runs independent calls together. "+
		"Only what the script prints or returns reaches you, so filter a large result here instead of reading it into the turn. "+
		"searchTools(query), describeTool(name) and ALL_TOOLS read the catalogue; text(x) and image(mime, base64) build the returned content; console.log is the output. "+
		"timeout is the seconds to run, default 60 and at most 600.",
		object(map[string]any{
			"script":  strProp("The whole job, in one async script. Return the value the next step needs."),
			"timeout": intProp("Seconds the script may run. Default 60, at most 600."),
		}, "script"), r.codeTool)
}

// codeTool runs one script and renders its result.
func (r *registry) codeTool(ctx context.Context, raw json.RawMessage) string {
	var a struct {
		Script  string `json:"script"`
		Timeout int    `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	res, err := r.code.Job(ctx, a.Script, codeLimit(a.Timeout))
	if err != nil {
		return "error: " + err.Error()
	}
	return formatCodeResult(res)
}

// codeLimit is how long a script may run: the default when it names none, and
// the cap when it asks for more than one job should hold a turn.
func codeLimit(seconds int) time.Duration {
	if seconds <= 0 {
		return codeTimeout
	}
	return min(time.Duration(seconds)*time.Second, codeTimeoutCap)
}

// formatCodeResult is what the model reads: the script's output, then its
// value, or the script's own error with whatever it printed before it.
func formatCodeResult(res CodeResult) string {
	stdout := strings.TrimRight(res.Stdout, "\n")
	value := renderCodeValue(res.Result)
	if res.Err != "" {
		body := res.Err
		if stdout != "" {
			body = stdout + "\n" + body
		}
		return clip("error: "+body, codeOutputCap)
	}
	switch {
	case stdout != "" && value != "":
		return clip(stdout+"\n"+value, codeOutputCap)
	case stdout != "":
		return clip(stdout, codeOutputCap)
	case value != "":
		return clip(value, codeOutputCap)
	}
	return "(no output)"
}

// renderCodeValue turns the script's resolved value into the text a result
// carries. A string is itself, a text or image content object is its own line,
// an array of those is their lines, and anything else is its JSON.
func renderCodeValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	return renderCodePart(value)
}

// renderCodePart is renderCodeValue's walk over the decoded value.
func renderCodePart(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		if !hasCodeContent(v) {
			return encodeCodeJSON(v)
		}
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if part := renderCodePart(item); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		if text, ok := v["text"].(string); ok && len(v) == 1 {
			return text
		}
		if image, ok := v["image"].(map[string]any); ok {
			mime, _ := image["mime"].(string)
			if mime != "" {
				return "[image: " + mime + "]"
			}
			return "[image]"
		}
		return encodeCodeJSON(v)
	}
	return encodeCodeJSON(value)
}

// hasCodeContent reports whether an array is a list of content parts.
func hasCodeContent(items []any) bool {
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := m["text"]; ok {
			return true
		}
		if _, ok := m["image"]; ok {
			return true
		}
	}
	return false
}

// encodeCodeJSON renders one value as compact JSON, which is the last resort.
func encodeCodeJSON(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(b)
}

// catalogEntry is one tool a script can see: enough to pick it, and for a
// described tool, enough to call it.
type catalogEntry struct {
	Name        string `json:"name"`
	Origin      string `json:"origin"`
	Exposure    string `json:"exposure"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters,omitempty"`
}

// scriptCall answers one of a script's frames. A tool call goes through the one
// execution path every door shares, so a hidden tool is refused and a codemode
// tool is reachable. A catalogue read is answered from the registry's own list.
func (r *registry) scriptCall(ctx context.Context, frame bridgeFrame) (string, error) {
	r.ensureMCP()
	switch frame.Catalog {
	case "":
		// The script door cannot call itself: one bridge serves one script, so
		// a nested code call would wait on the job that asked for it.
		if frame.Tool == "code" {
			return "", errors.New("code cannot run a script from a script")
		}
		return r.callTool(ctx, frame.Tool, frame.Args)
	case "search":
		return r.scriptSearch(frame.Query, frame.Limit)
	case "describe":
		return r.scriptDescribe(frame.Query)
	case "all":
		return r.scriptAll()
	}
	return "", fmt.Errorf("catalog %q is not one of search, describe or all", frame.Catalog)
}

// scriptSearch matches the deferred catalogue the way tool_search does, without
// declaring anything: a script reaches the pool, not the model's tool list.
func (r *registry) scriptSearch(query string, limit int) (string, error) {
	if limit <= 0 {
		limit = defaultToolSearchLimit
	}
	hits := searchHits(r.catalog(), query, limit)
	entries := make([]catalogEntry, 0, len(hits))
	for _, hit := range hits {
		spec := r.fns[hit.Name]
		entries = append(entries, catalogEntry{
			Name:        hit.Name,
			Origin:      hit.Origin,
			Exposure:    string(spec.exposure),
			Description: hit.Desc,
		})
	}
	return encodeJSON(entries)
}

// scriptDescribe names one tool, its schema and its exposure. Any tool the
// sandbox may call can be described, hidden ones never.
func (r *registry) scriptDescribe(name string) (string, error) {
	spec, ok := r.fns[name]
	if !ok {
		return "", fmt.Errorf("no tool named %q", name)
	}
	if spec.exposure == ExposureHidden {
		return "", fmt.Errorf("tool %q is hidden: no door reaches it", name)
	}
	return encodeJSON(catalogEntry{
		Name:        name,
		Origin:      spec.origin,
		Exposure:    string(spec.exposure),
		Description: oneLine(spec.about),
		Parameters:  spec.decl.Function.Parameters,
	})
}

// scriptAll lists every tool the sandbox may call, so a script can pick one by
// name without a search. A hidden tool never appears, and neither does the
// script door itself.
func (r *registry) scriptAll() (string, error) {
	entries := make([]catalogEntry, 0, len(r.fns))
	for _, name := range r.names() {
		spec := r.fns[name]
		if spec.exposure == ExposureHidden || name == "code" {
			continue
		}
		entries = append(entries, catalogEntry{
			Name:        name,
			Origin:      spec.origin,
			Exposure:    string(spec.exposure),
			Description: oneLine(spec.about),
		})
	}
	return encodeJSON(entries)
}

// encodeJSON renders one catalogue answer as the text a frame carries.
func encodeJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
