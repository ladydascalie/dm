package sin

// The page partition: one browser, many lanes. The pool gives every socket
// connection a lane and every page a visible id that no other lane can name.
// The browser's own page ids never reach a lane, and a lane that disconnects
// takes its ids with it: the counter never rewinds, so a later lane is never
// handed a page it did not make.
//
// The rules hold for a page-bearing server, which is one whose surface lists
// list_pages. Its calls and results pass through this file:
//   - a pageId in the arguments must be one of the lane's visible ids, and it is
//     translated to the browser's id before the call;
//   - list_pages keeps the lane's rows, rewrites their ids and drops the rest;
//   - new_page is attributed by reading the page list either side of the call
//     under the server's page lock, so a concurrent lane cannot be credited
//     with the page;
//   - every other result has the known page ids rewritten into the lane's view.
//
// A server without a page surface is untouched: its arguments and results are
// passed through whole.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

const (
	// pageArgKey is the argument a page tool takes to name the page it drives.
	pageArgKey = "pageId"
	// pageToolListPages lists every page the browser holds and pageToolNewPage
	// makes one. The pair is what makes a server page-bearing.
	pageToolListPages = "list_pages"
	pageToolNewPage   = "new_page"
	// pageLaneMark stands where a page id the lane does not own would be. A lane
	// never reads another lane's id, because an id it cannot use is worse than a
	// word saying why.
	pageLaneMark = "[a page this lane does not own]"
)

// pageToolName reports whether a tool carries the page id space.
func pageToolName(name string) bool {
	return name == pageToolListPages || name == pageToolNewPage
}

// pageListTool reports whether a tool answers with the browser's page list. The
// probe showed list_pages, new_page and the page selectors all answer with the
// list, so for those the lane reads its rows and nothing else. Any other tool of
// a page-bearing server gets the id rewrite alone, because its text is not a
// page list and a line that looked like one must not be dropped.
func pageListTool(name string) bool {
	switch name {
	case pageToolListPages, pageToolNewPage, "select_page", "close_page":
		return true
	}
	return false
}

// pageSurface reports whether a tool listing names a page list, which is what
// makes a server page-bearing.
func pageSurface(tools []MCPTool) bool {
	for _, t := range tools {
		if t.Name == pageToolListPages {
			return true
		}
	}
	return false
}

// poolPage is one page the host issued: the browser's own id behind the lane's
// visible id, the lane that owns it, and the server whose browser holds it.
type poolPage struct {
	real   int64
	lane   int
	server string
}

// poolPages is the host's page id space. next never rewinds, so a released id
// is never issued again; ownership is checked on every call, so one lane cannot
// name another lane's page by guessing.
type poolPages struct {
	mu      sync.Mutex
	next    int
	byVis   map[int]poolPage
	byReal  map[int64]int
	retired map[int64]bool
}

// newPoolPages is an empty id space: no page, no lane.
func newPoolPages() poolPages {
	return poolPages{
		byVis:   map[int]poolPage{},
		byReal:  map[int64]int{},
		retired: map[int64]bool{},
	}
}

// issue gives one real page its visible id for one lane.
func (s *poolPages) issue(server string, real int64, lane int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.byVis[s.next] = poolPage{real: real, lane: lane, server: server}
	s.byReal[real] = s.next
	delete(s.retired, real)
	return s.next
}

// page returns the row one visible id names.
func (s *poolPages) page(visible int) (poolPage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.byVis[visible]
	return row, ok
}

// visibleFor is the id one lane reads for one real page.
func (s *poolPages) visibleFor(real int64, lane int) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	visible, ok := s.byReal[real]
	if !ok {
		return 0, false
	}
	if s.byVis[visible].lane != lane {
		return 0, false
	}
	return visible, true
}

// releaseServer retires every page one server held. A browser that had to be
// dialed again numbers its pages from the start, so a visible id kept across the
// re-dial would point at whatever page the new process handed that number to.
func (s *poolPages) releaseServer(server string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for visible, row := range s.byVis {
		if row.server != server {
			continue
		}
		delete(s.byVis, visible)
		delete(s.byReal, row.real)
		s.retired[row.real] = true
	}
}

// release retires a lane's pages. Their visible ids are gone for good, and the
// real ids are remembered only to keep them out of another lane's view.
func (s *poolPages) release(lane int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for visible, row := range s.byVis {
		if row.lane != lane {
			continue
		}
		delete(s.byVis, visible)
		delete(s.byReal, row.real)
		s.retired[row.real] = true
	}
}

// live reports how many pages the space still holds, which is a lane's pages
// while it is connected and none after it goes.
func (s *poolPages) live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byVis)
}

// view rewrites every known page id in one text into what the lane may read:
// its own visible id, or a mark saying the page is not its. A number the host
// never issued is left alone, because it is not a page id it knows.
func (s *poolPages) view(text string, lane int) string {
	if text == "" {
		return text
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for i := 0; i < len(text); {
		if text[i] < '0' || text[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(text) && text[j] >= '0' && text[j] <= '9' {
			j++
		}
		// A digit run inside a longer token is not a page id: a negative number
		// and a decimal fraction both stay as they are.
		if (i > 0 && (text[i-1] == '-' || text[i-1] == '.')) || (j < len(text) && text[j] == '.') {
			i = j
			continue
		}
		n, err := strconv.ParseInt(text[i:j], 10, 64)
		if err != nil {
			i = j
			continue
		}
		visible, owned, known := s.lookupLocked(n, lane)
		if !known {
			i = j
			continue
		}
		b.WriteString(text[last:i])
		if owned {
			b.WriteString(strconv.Itoa(visible))
		} else {
			b.WriteString(pageLaneMark)
		}
		last = j
		i = j
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// lookupLocked maps one real page id to the lane's view. known is false for a
// number the host never issued, and owned is false for another lane's page and
// for a released one.
func (s *poolPages) lookupLocked(real int64, lane int) (visible int, owned bool, known bool) {
	if v, ok := s.byReal[real]; ok {
		return v, s.byVis[v].lane == lane, true
	}
	if s.retired[real] {
		return 0, false, true
	}
	return 0, false, false
}

// pageList cuts one page list to the lane's pages: a row the lane owns keeps its
// line with the lane's id, and a row for any other page is dropped, so the lane
// never learns that page exists.
func (s *poolPages) pageList(text string, lane int) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		row, isRow := pageRowLine(line)
		if !isRow {
			out = append(out, s.view(line, lane))
			continue
		}
		visible, owned := s.visibleFor(row.id, lane)
		if !owned {
			// The whole line goes, newline included, so a dropped page does not
			// leave a hole where it stood.
			continue
		}
		out = append(out, line[:row.start]+strconv.Itoa(visible)+line[row.end:])
	}
	return strings.Join(out, "\n")
}

// pageRow is one page line of a page list: the id it names and where that id
// sits in the line.
type pageRow struct {
	id         int64
	start, end int
}

// pageRows reads every page line out of a page list, so the host can compare two
// lists and attribute a new page.
func pageRows(text string) []pageRow {
	var out []pageRow
	for _, line := range strings.Split(text, "\n") {
		if row, ok := pageRowLine(line); ok {
			out = append(out, row)
		}
	}
	return out
}

// pageRowLine reads one page line. A row is a line whose first number is written
// as an id ("1: New tab", "- 2. about:blank") or a line carrying an id field
// ("id: 3"). Any other line names no page, so a title holding a number is never
// mistaken for an id.
func pageRowLine(line string) (pageRow, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i+1 < len(line) && (line[i] == '-' || line[i] == '*') && (line[i+1] == ' ' || line[i+1] == '\t') {
		i += 2
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	if n, end, ok := leadingInt(line, i); ok && end < len(line) && (line[end] == ':' || line[end] == '.') {
		return pageRow{id: n, start: i, end: end}, true
	}
	lower := strings.ToLower(line)
	for k := 0; k >= 0; {
		at := strings.Index(lower[k:], "id:")
		if at < 0 {
			break
		}
		at += k
		if at > 0 {
			if c := lower[at-1]; c >= 'a' && c <= 'z' {
				k = at + 3
				continue
			}
		}
		j := at + 3
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if n, end, ok := leadingInt(line, j); ok {
			return pageRow{id: n, start: j, end: end}, true
		}
		break
	}
	return pageRow{}, false
}

// leadingInt reads the digits at i.
func leadingInt(line string, i int) (int64, int, bool) {
	j := i
	for j < len(line) && line[j] >= '0' && line[j] <= '9' {
		j++
	}
	if j == i {
		return 0, i, false
	}
	n, err := strconv.ParseInt(line[i:j], 10, 64)
	if err != nil {
		return 0, i, false
	}
	return n, j, true
}

// newPageID is the id the second list holds and the first does not: the page one
// call made. Zero when the lists do not name exactly one such page.
func newPageID(before, after map[int64]bool) int64 {
	var found int64
	count := 0
	for id := range after {
		if before[id] {
			continue
		}
		if count == 0 || id < found {
			found = id
		}
		count++
	}
	if count != 1 {
		return 0
	}
	return found
}

// pageRefusal is a call the lane may not make: a tool error, so the model reads
// the reason and the connection stays healthy.
func pageRefusal(text string) MCPResult {
	return MCPResult{IsError: true, Content: []MCPContent{{Type: "text", Text: text}}}
}

// callTool runs one tool for one lane. A page-bearing server's calls and results
// pass through the lane's page space; every other server is untouched.
func (p *MCPPool) callTool(ctx context.Context, s *poolServer, client MCPClient, lane int, name string, args json.RawMessage) (MCPResult, error) {
	if pageToolName(name) {
		// A page tool is on the surface even before a tools/list said so.
		s.markPages()
	}
	if !s.pageBearing() {
		return client.CallTool(ctx, name, args)
	}
	if name == pageToolNewPage {
		return p.newPage(ctx, s, client, lane, args)
	}
	translated, refusal, err := p.laneArgs(args, lane)
	if err != nil {
		return MCPResult{}, err
	}
	if refusal != "" {
		return pageRefusal(refusal), nil
	}
	res, err := client.CallTool(ctx, name, translated)
	if err != nil {
		return MCPResult{}, err
	}
	if pageListTool(name) {
		return p.pageListResult(res, lane), nil
	}
	return p.pageViewResult(res, lane), nil
}

// newPage makes one page for one lane: it attributes the page the browser made,
// gives the lane the next visible id and rewrites the result, so the lane reads
// its own id. The page list is read either side of the call under the server's
// page lock, so a concurrent lane cannot be credited with this page.
func (p *MCPPool) newPage(ctx context.Context, s *poolServer, client MCPClient, lane int, args json.RawMessage) (MCPResult, error) {
	translated, refusal, err := p.laneArgs(args, lane)
	if err != nil {
		return MCPResult{}, err
	}
	if refusal != "" {
		return pageRefusal(refusal), nil
	}
	s.pageMu.Lock()
	defer s.pageMu.Unlock()
	before, beforeErr := p.pageIDs(ctx, client)
	res, err := client.CallTool(ctx, pageToolNewPage, translated)
	if err != nil {
		return MCPResult{}, err
	}
	// Attribution is best effort: a page that cannot be named is still a page
	// the lane can reach through a later list, and a list failure must not undo
	// the call.
	if beforeErr != nil {
		return p.pageListResult(res, lane), nil
	}
	after, err := p.pageIDs(ctx, client)
	if err != nil {
		return p.pageListResult(res, lane), nil
	}
	if real := newPageID(before, after); real != 0 {
		p.pages.issue(s.def.Name, real, lane)
	}
	// The probed server answers new_page with the page list itself, so the list
	// rule is what keeps every other lane's page out of the lane's view.
	return p.pageListResult(res, lane), nil
}

// pageIDs reads the browser's own page ids through the list tool.
func (p *MCPPool) pageIDs(ctx context.Context, client MCPClient) (map[int64]bool, error) {
	res, err := client.CallTool(ctx, pageToolListPages, nil)
	if err != nil {
		return nil, err
	}
	ids := map[int64]bool{}
	for _, item := range res.Content {
		if item.Type != "text" {
			continue
		}
		for _, row := range pageRows(item.Text) {
			ids[row.id] = true
		}
	}
	return ids, nil
}

// laneArgs translates one call's pageId into the browser's own id, and refuses a
// page the lane does not own. Arguments with no pageId pass through untouched,
// so a server without pages never pays for this.
func (p *MCPPool) laneArgs(args json.RawMessage, lane int) (json.RawMessage, string, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !strings.Contains(string(args), `"`+pageArgKey+`"`) {
		return args, "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil {
		return nil, "", fmt.Errorf("mcp pool: tools/call arguments: %w", err)
	}
	raw, ok := fields[pageArgKey]
	if !ok {
		return args, "", nil
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil {
		return nil, fmt.Sprintf("%s %s is not a whole number: call %s to see the page ids this lane owns",
			pageArgKey, string(raw), pageToolListPages), nil
	}
	page, ok := p.pages.page(int(id))
	if !ok || page.lane != lane {
		return nil, fmt.Sprintf("%s %d is not this lane's: call %s to see the pages this lane owns",
			pageArgKey, id, pageToolListPages), nil
	}
	fields[pageArgKey] = json.RawMessage(strconv.FormatInt(page.real, 10))
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, "", fmt.Errorf("mcp pool: tools/call arguments: %w", err)
	}
	return out, "", nil
}

// pageListResult rewrites one page list into the lane's view.
func (p *MCPPool) pageListResult(res MCPResult, lane int) MCPResult {
	return p.pageContent(res, func(text string) string { return p.pages.pageList(text, lane) })
}

// pageViewResult rewrites the known page ids of one result into the lane's view.
func (p *MCPPool) pageViewResult(res MCPResult, lane int) MCPResult {
	return p.pageContent(res, func(text string) string { return p.pages.view(text, lane) })
}

// pageContent maps every text item of a result, keeping the tool's own verdict
// and every item the lane can read as it is.
func (p *MCPPool) pageContent(res MCPResult, rewrite func(string) string) MCPResult {
	out := MCPResult{IsError: res.IsError, Content: make([]MCPContent, 0, len(res.Content))}
	for _, item := range res.Content {
		if item.Type != "text" {
			out.Content = append(out.Content, item)
			continue
		}
		out.Content = append(out.Content, MCPContent{Type: item.Type, Text: rewrite(item.Text), MIME: item.MIME})
	}
	return out
}
