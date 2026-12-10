package sin

// tool_search is the door to the deferred tools: the model asks in words, sin
// matches names and descriptions, and every match is declared from the next
// request on. A tool that was already declared is never offered again.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// defaultToolSearchLimit is how many matches one search returns and loads when
// the call names no limit.
const defaultToolSearchLimit = 8

// mcpOriginPrefix is the origin every MCP tool carries.
const mcpOriginPrefix = "mcp:"

// addToolSearch declares the door. It is a direct tool: a door the model cannot
// call is not a door.
func (r *registry) addToolSearch() {
	r.add("tool_search", "Find a deferred MCP tool by name or description. Every match is declared on the next request.", object(map[string]any{
		"query": strProp("Text to find in a tool's name or its description. Case does not matter."),
		"limit": intProp("How many matches to return and declare. Default 8."),
	}, "query"), r.toolSearch)
}

// searchHit is one undeclared tool the catalog offers.
type searchHit struct {
	Name   string
	Origin string
	Desc   string
}

// toolSearch answers one search and declares what it matched. The result is
// text for the model: the origin, the name and a one-line description per hit,
// then what was loaded and which server never connected.
func (r *registry) toolSearch(_ context.Context, raw json.RawMessage) string {
	r.ensureMCP()
	var a struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return "error: " + err.Error()
	}
	limit := a.Limit
	if limit <= 0 {
		limit = defaultToolSearchLimit
	}
	catalog := r.deferredCatalog()
	hits := searchHits(catalog, a.Query, limit)

	var b strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&b, "%s  %s  %s\n", h.Origin, h.Name, h.Desc)
	}
	switch {
	case len(hits) > 0:
		r.loadTools(hits)
		fmt.Fprintf(&b, "\n%s loaded and declared from the next request\n", countTools(len(hits)))
	case len(catalog) == 0:
		b.WriteString("no undeclared tool to search: the catalog is empty\n")
	default:
		fmt.Fprintf(&b, "no undeclared tool matches %q\n", a.Query)
	}
	// One line, one mention: a server that failed to connect is named here
	// once, not once per hit and not once per search.
	if len(r.mcpFailed) > 0 {
		fmt.Fprintf(&b, "not connected: %s\n", strings.Join(r.mcpFailed, ", "))
	}
	return b.String()
}

// catalog is every deferred tool of the connected servers, sorted by name,
// whether or not a search already declared it. A hidden tool never reaches it,
// and neither does a tool whose exposure is another door.
func (r *registry) catalog() []searchHit {
	var out []searchHit
	for _, name := range r.names() {
		spec := r.fns[name]
		if !strings.HasPrefix(spec.origin, mcpOriginPrefix) || spec.exposure != ExposureDeferred {
			continue
		}
		out = append(out, searchHit{Name: name, Origin: spec.origin, Desc: oneLine(spec.about)})
	}
	return out
}

// deferredCatalog is the catalog minus what is already declared: what a search
// may still offer.
func (r *registry) deferredCatalog() []searchHit {
	all := r.catalog()
	out := make([]searchHit, 0, len(all))
	for _, hit := range all {
		if !r.declared(hit.Name) {
			out = append(out, hit)
		}
	}
	return out
}

// searchHits matches the query against the catalog: name hits first, then
// description hits, both case-insensitive, capped by limit.
func searchHits(catalog []searchHit, query string, limit int) []searchHit {
	q := strings.ToLower(strings.TrimSpace(query))
	var named, described []searchHit
	for _, h := range catalog {
		switch {
		case strings.Contains(strings.ToLower(h.Name), q):
			named = append(named, h)
		case strings.Contains(strings.ToLower(h.Desc), q):
			described = append(described, h)
		}
	}
	hits := append(named, described...)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// loadTools declares the matches. The registry holds them, so the next request
// sends them; the log records them, so a resumed session declares them too.
func (r *registry) loadTools(hits []searchHit) {
	for _, h := range hits {
		r.loaded[h.Name] = true
		if r.log == nil {
			continue
		}
		// A log that cannot take the record must not undo a load that already
		// happened, so the failure is a note and the load stands.
		if err := r.log.loadTool(h.Name, h.Origin); err != nil {
			r.notes = append(r.notes, "tool-load: "+err.Error())
		}
	}
}

// oneLine folds a description onto one line, so a hit is one row however the
// server wrote it.
func oneLine(s string) string {
	return clip(strings.Join(strings.Fields(s), " "), 200)
}

// countTools names a count with its noun.
func countTools(n int) string {
	if n == 1 {
		return "1 tool"
	}
	return fmt.Sprintf("%d tools", n)
}
