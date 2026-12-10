package sinview

// The resume picker: this workspace's session logs, newest first, each with the
// line that opened it. A session belongs to a directory, so the list is one
// workspace's and no other's. The prompt line is the picker's filter while it
// is open, so typing narrows the list with keys the operator already knows.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
// yet still gets a row: it may be the one that just opened.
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
		info, err := e.Info()
		if err != nil {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".jsonl")
		picks = append(picks, sessionPick{
			id:      id,
			line:    openingLine(filepath.Join(root, e.Name())),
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
func openingLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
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
		return firstLine(text)
	}
	return ""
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

// openResume fills the picker and shows it. quitOnEsc is the startup door,
// where esc leaves sin rather than returning to the frame.
func (m *model) openResume(quitOnEsc bool) {
	m.resume = sessionPicks(m.state, m.session)
	m.resumeOpen = true
	m.resumeSel = 0
	m.resumeQuit = quitOnEsc
	m.setInput("", 0)
	m.notice = ""
}

// closeResume puts the frame back.
func (m *model) closeResume() {
	m.resumeOpen = false
	m.resume = nil
	m.resumeSel = 0
	m.resumeQuit = false
	m.setInput("", 0)
}

// resumeMatches is the picker's list under the line typed so far: the id or the
// opening line, case-insensitively, in the newest-first order the root read.
func (m *model) resumeMatches() []sessionPick {
	q := strings.ToLower(strings.TrimSpace(string(m.prompt)))
	if q == "" {
		return m.resume
	}
	out := make([]sessionPick, 0, len(m.resume))
	for _, p := range m.resume {
		if strings.Contains(strings.ToLower(p.id), q) || strings.Contains(strings.ToLower(p.line), q) {
			out = append(out, p)
		}
	}
	return out
}

// resumeSelOf is the selected row, clamped to the list the filter keeps.
func (m *model) resumeSelOf(rows []sessionPick) int {
	if len(rows) == 0 {
		return 0
	}
	return min(max(m.resumeSel, 0), len(rows)-1)
}

// openPicked opens the highlighted session, through the same switch a
// /session line takes.
func (m *model) openPicked() {
	rows := m.resumeMatches()
	if len(rows) == 0 {
		return
	}
	id := rows[m.resumeSelOf(rows)].id
	startup := m.resumeQuit
	m.closeResume()
	if id != m.session {
		m.switchSession(id)
		return
	}
	if startup {
		m.notice, m.noticeErr = "session "+id, false
	}
}

// deletePicked removes one log. The open session is not the picker's to delete:
// its log is being written.
func (m *model) deletePicked() {
	rows := m.resumeMatches()
	if len(rows) == 0 {
		return
	}
	p := rows[m.resumeSelOf(rows)]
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
	if m.resumeSel >= len(m.resume) {
		m.resumeSel = max(len(m.resume)-1, 0)
	}
}
