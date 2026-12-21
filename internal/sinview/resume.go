package sinview

// The resume picker: this workspace's session logs, newest first, each with the
// line that opened it. A session belongs to a directory, so the list is one
// workspace's and no other's. The prompt line is the picker's filter while it
// is open, so typing narrows the list with keys the operator already knows.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dm/internal/palette"
	"dm/internal/sin"
)

// sessionPick is one row: the log's name, the line that opened it, and the
// facts that settle two similar openings.
type sessionPick struct {
	id      string
	line    string
	mod     time.Time
	size    int64
	current bool
}

// sessionPicks reads a workspace's session root. A log with no user message
// yet is not a conversation the operator can continue, so it gets no row: an
// open that wrote nothing is noise in a list of sessions.
func sessionPicks(root, current string) []sessionPick {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	picks := make([]sessionPick, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(root, e.Name())
		line, ok := openingLine(path)
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".jsonl")
		picks = append(picks, sessionPick{
			id:      id,
			line:    line,
			mod:     info.ModTime(),
			size:    info.Size(),
			current: id == current,
		})
	}
	// Newest first by the file's time, never by the rendered row: the display
	// drops the year, and two years of logs would sort as one.
	sort.Slice(picks, func(i, j int) bool { return picks[i].mod.After(picks[j].mod) })
	return picks
}

// openingLine is the first user line in a log, folded to one row. The scan stops
// at the first user message, so a long conversation costs one read to its top.
// ok is false when the log holds no user message: a run that opened a log and
// wrote nothing but its session note is not a conversation to continue, so it
// gets no row. An attachment-only turn is a turn with no text, so its line is
// empty and ok is still true.
func openingLine(path string) (line string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var r sin.Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.Kind != "msg" || r.Msg == nil || r.Msg.Role != "user" {
			continue
		}
		text := r.Input
		if text == "" {
			text = r.Msg.Content
		}
		return firstLine(text), true
	}
	return "", false
}

// firstLine is the first non-blank line with its whitespace folded, because a
// picker row is one row.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if s := strings.Join(strings.Fields(line), " "); s != "" {
			return s
		}
	}
	return ""
}

// selectedID is the log the preview reads: the row the filter and the
// selection settle on, or empty when the list holds nothing to preview.
func (m *model) selectedID() string {
	rows := m.resumeMatches()
	if len(rows) == 0 {
		return ""
	}
	return m.resume[rows[selIn(rows, m.resumeSel)]].id
}

// openResume fills the picker and shows it. At the startup door nothing is open
// yet, so esc leaves sin; under /session it only closes the list. A panel owns
// the frame until the next key, so the list refuses rather than opening under
// it, the same gate the model list asks.
func (m *model) openResume(quitOnEsc bool) {
	if why := m.frameBusy(); why != "" && !quitOnEsc {
		m.notice, m.noticeErr = why, true
		return
	}
	m.resume = sessionPicks(m.state, m.session)
	m.resumeOpen = true
	m.resumeSel = 0
	m.resumeQuit = quitOnEsc
	m.dropPreview()
	m.setInput("", 0)
	m.notice = ""
}

// dropPreview forgets the preview rows. Every door that changes what the list
// holds calls it, because the rows name one log and a list that changed has
// another one selected. A stale preview is worse than a missing one: it names a
// conversation the operator is not about to open.
func (m *model) dropPreview() {
	m.resumePreview = nil
	m.resumePreviewRuns = nil
	m.resumePreviewKey = ""
	m.resumePreviewWide = 0
}

// closeResume puts the frame back.
func (m *model) closeResume() {
	m.resumeOpen = false
	m.resume = nil
	m.resumeSel = 0
	m.resumeQuit = false
	m.dropPreview()
	m.setInput("", 0)
}

// resumeOptions is the list as the palette's fuzzy filter takes it: the
// opening line is the name, the id and its facts are the hint.
func (m *model) resumeOptions() []palette.Command {
	out := make([]palette.Command, 0, len(m.resume))
	for _, p := range m.resume {
		name := p.line
		if name == "" {
			name = "(no text)"
		}
		out = append(out, palette.Command{Name: name, Hint: m.resumeHint(p)})
	}
	return out
}

// resumeHint is the facts beside an opening line: how long ago the log was
// written, its size, and a name when the log has one. A log's id is the clock
// second it was created in, and the age already says when, so the timestamp is
// never printed twice. The open session needs no word either: the row carries
// the mark. The order is time first, because two rows that read alike are told
// apart by which one the operator touched most recently.
func (m *model) resumeHint(p sessionPick) string {
	meta := humanAge(m.clock().Sub(p.mod)) + "  " + sizeBytes(int(p.size))
	if name := sessionName(p.id); name != "" {
		meta += "  " + name
	}
	return meta
}

// humanAge is a duration as a reader says it. Under a minute is "just now";
// then the biggest unit that still has a count, so the label never grows past
// three words and never says "0m". A time in the future, which a clock skew
// can produce, is "just now" rather than a negative age.
func humanAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours())/24)
	default:
		return fmt.Sprintf("%dw ago", int(d.Hours())/24/7)
	}
}

// sessionName is the part of a log id that is a name rather than a clock. A
// minted id is a timestamp, alone or with a collision suffix; everything else
// was chosen by the operator or a lane's brief, and names the work.
func sessionName(id string) string {
	if _, _, ok := mintedAt(id); ok {
		return ""
	}
	return id
}

// mintedAt splits a minted id into the instant it was named for and its
// collision suffix. A run that opened no named session mints one from
// FreshSessionID, and the id's whole meaning is the clock second.
func mintedAt(id string) (time.Time, string, bool) {
	// The stamp is the id's head, and the collision suffix follows a dash:
	// 20060102-150405, then "" or "-2". Reading the head is what keeps a name
	// that happens to start with digits from reading as a minted one.
	if len(id) < 15 || id[8] != '-' {
		return time.Time{}, "", false
	}
	t, err := time.Parse("20060102-150405", id[:15])
	if err != nil {
		return time.Time{}, "", false
	}
	suffix := strings.TrimPrefix(id[15:], "-")
	if suffix != "" {
		if _, err := strconv.Atoi(suffix); err != nil {
			return time.Time{}, "", false
		}
	}
	return t, suffix, true
}

// resumeMatches is the rows the fuzzy filter keeps, as indexes into m.resume,
// best match first. The opening line is what a row is named, so the palette
// scores it, and the id is scored here as well: a session named by its brief
// is still found by the id a lane carries, and a minted id is hidden from the
// row but not from the search.
func (m *model) resumeMatches() []int {
	query := string(m.prompt)
	kept := palette.Filter(m.resumeOptions(), query)
	if query == "" {
		return kept
	}
	// A row the name filter dropped may still be the one the operator typed
	// the id of, so it joins the kept ones at the end. It is not ranked with
	// them: the name match is the better guess, and pushing a weak id match
	// above it would move the row under the selection.
	seen := make(map[int]bool, len(kept))
	for _, at := range kept {
		seen[at] = true
	}
	names := make([]palette.Command, len(m.resume))
	for i, p := range m.resume {
		names[i] = palette.Command{Name: p.id}
	}
	for _, at := range palette.Filter(names, query) {
		if !seen[at] {
			kept = append(kept, at)
		}
	}
	return kept
}

// openPicked opens the highlighted session, through the same switch a
// /session line takes.
func (m *model) openPicked() {
	rows := m.resumeMatches()
	if len(rows) == 0 {
		return
	}
	id := m.resume[rows[selIn(rows, m.resumeSel)]].id
	m.closeResume()
	if id != m.session || m.log == nil {
		m.switchSession(id)
		return
	}
	m.notice, m.noticeErr = "session "+id, false
}

// deletePicked removes one log. The open session is not the picker's to delete:
// its log is being written.
func (m *model) deletePicked() {
	rows := m.resumeMatches()
	if len(rows) == 0 {
		return
	}
	p := m.resume[rows[selIn(rows, m.resumeSel)]]
	if p.current {
		m.notice, m.noticeErr = "cannot delete the open session", true
		return
	}
	if err := os.Remove(filepath.Join(m.state, p.id+".jsonl")); err != nil {
		m.notice, m.noticeErr = "delete: "+err.Error(), true
		return
	}
	m.notice, m.noticeErr = "deleted "+p.id, false
	m.resume = sessionPicks(m.state, m.session)
	m.dropPreview()
	if m.resumeSel >= len(m.resume) {
		m.resumeSel = max(len(m.resume)-1, 0)
	}
}
