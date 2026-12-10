package sin

// The page partition, over the fake helper's page tools: one browser, two
// lanes, and no lane able to read or drive another's page. The helper hands out
// real ids that never repeat, the way the probed server does, so a test can
// prove the host rewrites them rather than passing them through.

import (
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// partitionText joins a result's text items.
func partitionText(res MCPResult) string {
	var parts []string
	for _, item := range res.Content {
		if item.Type == "text" {
			parts = append(parts, item.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// partitionPageIDs is the ids one lane reads from a page list.
func partitionPageIDs(t *testing.T, c *poolConn, server string) []int {
	t.Helper()
	res, err := c.callTool(server, pageToolListPages, "{}")
	if err != nil {
		t.Fatalf("list_pages: %v", err)
	}
	if res.IsError {
		t.Fatalf("list_pages answered an error: %s", partitionText(res))
	}
	var ids []int
	for _, line := range strings.Split(partitionText(res), "\n") {
		idText, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(rest) == "" {
			continue
		}
		id, convErr := strconv.Atoi(strings.TrimSpace(idText))
		if convErr != nil {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// partitionAwaitPages waits until the host's page space holds n pages, which is
// how a release becomes visible to a test.
func partitionAwaitPages(t *testing.T, h *poolHarness, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := h.pool.pages.live(); got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host still holds %d pages, want %d", h.pool.pages.live(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestMCPPartitionLaneKeepsItsOwnPages proves a lane reads only its pages, that
// a new page comes back in the lane's own ids, and that another lane's id, or a
// browser id the lane was never given, is refused as a tool error.
func TestMCPPartitionLaneKeepsItsOwnPages(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"chrome": "pages"})
	h := startMCPPool(t, "partition-lanes", servers)
	a := h.dial()

	tools, err := a.listTools("chrome")
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 3 {
		t.Fatalf("tools = %d, want the fake page surface's three", len(tools))
	}
	readMCPHelperPID(t, pids["chrome"])

	// The browser's own first page belongs to nobody, so a lane that has made
	// nothing sees nothing.
	if ids := partitionPageIDs(t, a, "chrome"); len(ids) != 0 {
		t.Fatalf("lane A reads %v before it made a page", ids)
	}

	// A's page is the browser's page 2, and A reads it as 1.
	res, err := a.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 1 created") {
		t.Fatalf("A's new_page result = %q, want its own id", got)
	}
	if ids := partitionPageIDs(t, a, "chrome"); !slices.Equal(ids, []int{1}) {
		t.Fatalf("A reads pages %v, want just its own 1", ids)
	}

	// A second lane gets the next id and sees only its own page.
	b := h.dial()
	res, err = b.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 2 created") {
		t.Fatalf("B's new_page result = %q, want its own id", got)
	}
	if ids := partitionPageIDs(t, b, "chrome"); !slices.Equal(ids, []int{2}) {
		t.Fatalf("B reads pages %v, want just its own 2", ids)
	}
	// One line of evidence for the report: the browser holds pages 1, 2 and 3,
	// and each lane reads one row.
	list, err := b.callTool("chrome", pageToolListPages, "{}")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("lane B's list_pages over a browser with three pages:\n%s", partitionText(list))

	// B naming A's page is a tool error, not a transport failure and not a
	// panic: the connection answers the next call.
	res, err = b.callTool("chrome", "select_page", `{"pageId":1}`)
	if err != nil {
		t.Fatalf("selecting another lane's page: %v", err)
	}
	if !res.IsError {
		t.Fatalf("B drove A's page: %q", partitionText(res))
	}
	if got, want := partitionText(res), "pageId 1 is not this lane's: call list_pages to see the pages this lane owns"; got != want {
		t.Fatalf("refusal = %q, want %q", got, want)
	} else {
		t.Logf("refusal: %s", got)
	}

	// A browser id the lane was never given is refused the same way.
	res, err = b.callTool("chrome", "select_page", `{"pageId":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("B drove browser page 3: %q", partitionText(res))
	}

	// A pageId that is not a whole number is refused with its own reason.
	res, err = b.callTool("chrome", "select_page", `{"pageId":"2"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "is not a whole number") {
		t.Fatalf("malformed pageId = %q, want the malformed refusal", got)
	}

	// B's own page works, and the answer carries B's id rather than 3.
	res, err = b.callTool("chrome", "select_page", `{"pageId":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("B's own page was refused: %q", partitionText(res))
	}
	if got, want := partitionText(res), "page 2 selected"; got != want {
		t.Fatalf("select_page result = %q, want %q", got, want)
	}

	// A's view did not move.
	if ids := partitionPageIDs(t, a, "chrome"); !slices.Equal(ids, []int{1}) {
		t.Fatalf("A reads pages %v after B's calls, want just 1", ids)
	}
}

// TestMCPPartitionReleasedLaneIsNeverReissued proves a disconnecting lane
// releases its pages and that no later lane is handed its ids: the counter never
// rewinds, and the filter still holds after the reconnect.
func TestMCPPartitionReleasedLaneIsNeverReissued(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"chrome": "pages"})
	h := startMCPPool(t, "partition-release", servers)

	a := h.dial()
	res, err := a.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 1 created") {
		t.Fatalf("A's new_page result = %q", got)
	}
	readMCPHelperPID(t, pids["chrome"])

	// The lane goes away, and the host lets its pages go with it.
	if err := a.conn.Close(); err != nil {
		t.Fatalf("close A: %v", err)
	}
	partitionAwaitPages(t, h, 0)

	// A new lane owns nothing, sees nothing of A's, and gets a fresh id rather
	// than A's released one.
	b := h.dial()
	if ids := partitionPageIDs(t, b, "chrome"); len(ids) != 0 {
		t.Fatalf("the new lane reads %v, want nothing of the released lane", ids)
	}
	res, err = b.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 2 created") {
		t.Fatalf("the new lane's new_page result = %q, want the next id, never a released one", got)
	}
	if ids := partitionPageIDs(t, b, "chrome"); !slices.Equal(ids, []int{2}) {
		t.Fatalf("the new lane reads pages %v, want just its own 2", ids)
	}
	res, err = b.callTool("chrome", "select_page", `{"pageId":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("the new lane drove the released page: %q", partitionText(res))
	}
}

// TestMCPPartitionRedialForgetsPages proves a browser that had to be dialed again
// starts with no lane pages: the new process numbers its pages from the start,
// so a visible id kept across the re-dial would name whatever page the new
// process gave that number.
func TestMCPPartitionRedialForgetsPages(t *testing.T) {
	servers, pids := mcpPoolServers(t, map[string]string{"chrome": "pages"})
	h := startMCPPool(t, "partition-redial", servers)
	a := h.dial()

	res, err := a.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 1 created") {
		t.Fatalf("A's new_page result = %q", got)
	}
	pid := readMCPHelperPID(t, pids["chrome"])

	// The browser process dies, and the pool dials a new one on the next call.
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if err := mcpHelperGoneWithin(pid, 5*time.Second); err != nil {
		t.Fatalf("the browser did not die: %v", err)
	}
	if ids := partitionPageIDs(t, a, "chrome"); len(ids) != 0 {
		t.Fatalf("the lane reads %v after the re-dial, want nothing", ids)
	}
	partitionAwaitPages(t, h, 0)

	// Its old id is refused, because that page went with the process.
	res, err = a.callTool("chrome", "select_page", `{"pageId":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("the lane drove a page that no longer exists: %q", partitionText(res))
	}
	// A fresh page gets a fresh id, never the id the dead browser held.
	res, err = a.callTool("chrome", pageToolNewPage, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if got := partitionText(res); !strings.Contains(got, "page 2 created") {
		t.Fatalf("new_page after the re-dial = %q, want the next id", got)
	}
}

// TestMCPPartitionLeavesPlainServersAlone proves a server without a page surface
// is passed through whole: its arguments are not inspected and its text is not
// rewritten.
func TestMCPPartitionLeavesPlainServersAlone(t *testing.T) {
	servers, _ := mcpPoolServers(t, map[string]string{"plain": ""})
	h := startMCPPool(t, "partition-plain", servers)
	c := h.dial()

	// A pageId argument reaches a server that never asked for the partition.
	res, err := c.callTool("plain", "echo", `{"text":"plain","pageId":1}`)
	if err != nil {
		t.Fatalf("a plain server's call: %v", err)
	}
	if res.IsError || partitionText(res) != "plain" {
		t.Fatalf("plain call = %q (isError %v), want plain", partitionText(res), res.IsError)
	}

	// Its text is its own: a number that looks like a page id stays as written.
	res, err = c.callTool("plain", "echo", `{"text":"page 7 selected"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := partitionText(res), "page 7 selected"; got != want {
		t.Fatalf("plain result = %q, want %q", got, want)
	}
	if got := h.pool.pages.live(); got != 0 {
		t.Fatalf("the page space holds %d pages for a server without pages", got)
	}
}
