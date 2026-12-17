package sinview

// The file list: the workspace's files, ranked through the mention token the
// line holds. A typed "@" opens it the way a typed slash opens the command
// picker, and tab or enter completes the path into the line. The tree is read
// once per workspace and kept, because the read is the only cost here: the
// ranking and the rows are free.

import (
	"bytes"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"dm/internal/cells"
	"dm/internal/palette"
	"dm/internal/segment"
	"dm/internal/tui"
)

// filesCap bounds a tree read. A list nobody can finish reading is worse than a
// list that stops, so a workspace past this many paths keeps the head of it and
// the notice says it was cut.
const filesCap = 5000

// filesListed is what a tree read hands back: the paths in read order, whether
// the cap cut them, how many were dropped because the line cannot carry them,
// the workspace they were read under, and the reason there are none.
type filesListed struct {
	dir     string
	paths   []string
	cut     bool
	dropped int
	err     error
}

// mention is the "@" token under the caret: where its run starts and ends in the
// line, and the query after the "@" that the list ranks on.
type mention struct {
	start, end int
	query      string
}

// mentionToken reads the run of non-space runes that ends at the caret. It is a
// mention only when the run's first rune is "@", so an email address, whose "@"
// sits inside the run, is not one, and a run at the line's start with no "@" is
// not one either. The run ends at the caret, so a caret moved to the "@" or
// before it reads no mention and the list closes; runes after the caret are not
// part of the token, so a caret inside the word keeps it open and completion
// leaves them where they are.
func mentionToken(prompt []rune, caret int) (mention, bool) {
	caret = min(max(caret, 0), len(prompt))
	start := caret
	for start > 0 && !unicode.IsSpace(prompt[start-1]) {
		start--
	}
	if start >= caret || prompt[start] != '@' {
		return mention{}, false
	}
	return mention{start: start, end: caret, query: string(prompt[start+1 : caret])}, true
}

// mentionOpen says the file list owns the frame: the caret sits in a mention
// token and no other list or panel stands over it. It is derived from the line
// and never a flag, so a space, a backspace past the "@" or a caret moved out of
// the run closes the list by the same rule that opened it.
//
// An esc is the one thing a derivation cannot express, because esc must leave
// the line exactly as it is. closeMention records the line and the caret it was
// dismissed at, and the router drops that record on the next key that edits the
// line or moves the caret, so the list comes back on the operator's next edit
// and on nothing else.
func (m *model) mentionOpen() bool {
	if m.panel != nil || m.resumeOpen || m.modelOpen || m.keyOpen || m.annotate {
		return false
	}
	if m.mentionShut == string(m.prompt) && m.mentionShutAt == m.caret {
		return false
	}
	_, ok := mentionToken(m.prompt, m.caret)
	return ok
}

// closeMention shuts the list where it stands. The line is untouched: the
// dismissal is written down instead, and the next edit or caret move opens the
// list again.
func (m *model) closeMention() {
	m.mentionShut, m.mentionShutAt = string(m.prompt), m.caret
}

// mentionSpan is the caret's mention token as a span of the line, zero when
// there is none. It is the one reading of the token the paint and the keys
// share, so a row cannot paint a run the keys would not complete.
func (m *model) mentionSpan() mention {
	tok, _ := mentionToken(m.prompt, m.caret)
	return tok
}

// fileQuery is the token after its "@", which is what the filter ranks. An
// empty query keeps every path in read order.
func (m *model) fileQuery() string {
	return m.mentionSpan().query
}

// fileMatches is the list filtered against the query: indexes into m.files, best
// match first and the read order for an empty query. The path is the whole
// candidate, so there is one scorer in the program and it is the palette's.
//
// The answer is cached by query, and the cache is derived state, not a decision,
// so a paint may fill it: the key path settles it before it reads a pick, and a
// frame asks again for the query it is about to paint. Ranking five thousand
// paths costs milliseconds, and a frame is built on every tick of a running
// turn, so a list open across a turn would otherwise re-rank the tree twenty
// times a second to paint rows the operator already saw.
func (m *model) fileMatches() []int {
	q := m.fileQuery()
	if m.filesMatchQuery == q && m.filesMatch != nil {
		return m.filesMatch
	}
	rows := palette.Filter(m.fileOpts, q)
	m.filesMatch, m.filesMatchQuery = rows, q
	return rows
}

// settleFilePick records the selection for the query the line holds now, so a
// changed query starts again on the best match and a shorter list keeps the
// cursor inside it. The rows come back for the caller to use.
func (m *model) settleFilePick() []int {
	rows := m.fileMatches()
	q := m.fileQuery()
	if q != m.filesQuery {
		m.filesSel, m.filesQuery = 0, q
	}
	if len(rows) == 0 {
		m.filesSel = 0
	} else {
		m.filesSel = min(max(m.filesSel, 0), len(rows)-1)
	}
	return rows
}

// filePickSel is the row the list paints as selected. The pick is read as the
// last key settled it; a query typed since then puts the selection on the first
// row without writing the model, because paint is not a place that changes
// state. A list with no rows has no selection.
func (m *model) filePickSel(rows []int) int {
	if len(rows) == 0 {
		return -1
	}
	sel := m.filesSel
	if m.fileQuery() != m.filesQuery {
		sel = 0
	}
	return selIn(rows, sel)
}

// insertFile completes the highlighted path into the line, replacing the whole
// token with "@" and the path. The "@" stays because it is the mark the sending
// side reads: a token is a mention when its first rune is "@", so the completed
// line is what makes the file attach, and a bare path would be prose the model
// reads and no file it receives. space adds one trailing space: tab leaves the
// caret against the path so the operator keeps typing, and enter leaves the one
// space that closes the list by its own rule. A list with no rows completes
// nothing.
func (m *model) insertFile(rows []int, space bool) {
	tok := m.mentionSpan()
	if tok.end <= tok.start || len(rows) == 0 {
		return
	}
	text := "@" + m.files[rows[m.filePickSel(rows)]]
	if space {
		text += " "
	}
	line := make([]rune, 0, len(m.prompt)+len(text))
	line = append(line, m.prompt[:tok.start]...)
	line = append(line, []rune(text)...)
	line = append(line, m.prompt[tok.end:]...)
	m.setInput(string(line), tok.start+len([]rune(text)))
	// The completed text still opens on "@", so the token rule alone would keep
	// the list up over the path just taken. It is shut the way esc shuts it, on
	// the line and caret the completion left, so the operator sees the line they
	// made and the next edit is what opens the list again.
	m.closeMention()
}

// readFiles asks for the tree the first mention under a workspace needs. It is
// read off the key path as a tui.Cmd, so the frame keeps painting while it runs,
// and the rows outlive the list: a second "@" under the same workspace opens
// them for free. A read already in flight is not asked for twice, and a tree this
// workspace already answered for, cut or failed alike, is not read again.
func (m *model) readFiles() []tui.Cmd {
	if m.filesDone && m.filesFor == m.workspace {
		return nil
	}
	if m.filesReading {
		return nil
	}
	m.filesReading = true
	m.notice, m.noticeErr = "", false
	dir, read := m.workspace, m.fileList
	if read == nil {
		read = listFiles
	}
	return []tui.Cmd{{Read: func() any { return read(dir) }}}
}

// applyFiles takes the tree read's answer. A failed read is one error notice and
// no list, because a tree nobody could read is not a choice. The workspace is
// recorded either way, so a tree that failed is not read again on every key.
func (m *model) applyFiles(f filesListed) {
	m.filesReading = false
	m.filesFor, m.filesDone = f.dir, true
	if f.err != nil {
		m.files, m.filesCol, m.filesErr, m.fileOpts = nil, 0, f.err, nil
		m.filesMatch, m.filesMatchQuery, m.filesDropped = nil, "", 0
		m.notice, m.noticeErr = "files: "+f.err.Error(), true
		return
	}
	m.files, m.filesErr, m.filesDropped = f.paths, nil, f.dropped
	m.filesSel, m.filesQuery = 0, ""
	m.filesMatch, m.filesMatchQuery = nil, ""
	// The column and the filter's own candidate list are built here, once over
	// the whole tree: the hints stay still as the query narrows, and a frame that
	// ranks five thousand paths does not build them again to do it.
	m.filesCol = 0
	m.fileOpts = make([]palette.Command, 0, len(m.files))
	for _, p := range m.files {
		m.filesCol = max(m.filesCol, cells.Cells(p))
		m.fileOpts = append(m.fileOpts, palette.Command{Name: p})
	}
	switch {
	case f.cut:
		m.notice, m.noticeErr = fmt.Sprintf("files: %d paths listed, more not shown", len(m.files)), false
	default:
		m.notice, m.noticeErr = "", false
	}
}

// listFiles reads the workspace's tree: git's own list when the directory is a
// repository, a bounded walk when it is not. The read order is the order the
// rows paint in, so two opens of one workspace list the same paths.
//
// The candidates this list cannot offer are dropped here and nowhere else, so the
// ranking, the rows and the insert all read one list and cannot disagree about
// which paths exist.
func listFiles(dir string) filesListed {
	root := dir
	if root == "" {
		root = "."
	}
	if paths, cut, err := gitFiles(root); err == nil {
		return listed(dir, paths, cut)
	}
	return fallbackFiles(dir, root)
}

// fallbackFiles is the read for a directory git will not answer for: the bounded
// walk, then the same carry rule the git read gets.
func fallbackFiles(dir, root string) filesListed {
	paths, cut, err := walkFiles(root)
	if err != nil {
		return filesListed{dir: dir, err: err}
	}
	return listed(dir, paths, cut)
}

// listed is the one place a read becomes a list: every path is measured against
// what a mention can carry, so both reads and every test reach the same rule.
func listed(dir string, paths []string, cut bool) filesListed {
	kept, dropped := carryable(paths)
	return filesListed{dir: dir, paths: kept, cut: cut, dropped: dropped}
}

// carryable keeps the paths a mention can carry and counts the ones it cannot.
//
// The @grammar ends a token at the next space, and both readers keep it: the
// view derives the token from the caret, and the sending side reads the line back
// with the same rule. So a path holding a space cannot survive a pick. Offering
// one would build a line whose token names a shorter path, and the operator would
// read an error about a file they never chose. The rule here is the one the
// feature can honestly keep: offer only what the line can carry.
func carryable(paths []string) ([]string, int) {
	kept := make([]string, 0, len(paths))
	dropped := 0
	for _, p := range paths {
		if strings.ContainsFunc(p, unicode.IsSpace) {
			dropped++
			continue
		}
		kept = append(kept, p)
	}
	return kept, dropped
}

// splitNul cuts git's -z output into paths and keeps the head of a list past the
// cap, saying so when it cut.
func splitNul(out []byte) ([]string, bool) {
	fields := bytes.Split(out, []byte{0})
	paths := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) == 0 {
			continue
		}
		if len(paths) == filesCap {
			return paths, true
		}
		paths = append(paths, string(f))
	}
	return paths, false
}

// gitFiles asks git for the workspace's files: tracked and untracked, with the
// ignore rules applied, so the list is what the operator's own tools see. The
// paths come back relative to the workspace, and NUL-separated so a name with a
// newline in it stays one path.
func gitFiles(root string) ([]string, bool, error) {
	cmd := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, false, err
	}
	paths, cut := splitNul(out)
	return paths, cut, nil
}

// walkSkip is what a fallback walk never enters: the directories whose contents
// are not the operator's work and would drown it.
var walkSkip = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	".dungeon":     true,
}

// walkFiles is the fallback for a directory git will not answer for: a walk
// under the workspace that skips what nobody means to mention, capped at the
// same number of paths. A directory it cannot read is passed over, because one
// unreadable corner is no reason to refuse the tree.
func walkFiles(root string) ([]string, bool, error) {
	var paths []string
	cut := false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil
		}
		if d.IsDir() {
			if p != root && walkSkip[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		if len(paths) == filesCap {
			cut = true
			return fs.SkipAll
		}
		paths = append(paths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return paths, cut, nil
}

// fileDir is a path's directory, empty at the workspace root where there is no
// directory to name beside the path.
func fileDir(p string) string {
	d := filepath.Dir(p)
	if d == "." || d == "/" || d == "" {
		return ""
	}
	return filepath.ToSlash(d)
}

// fileRows paints the file list: one row per path the filter keeps, or one dim
// row when it keeps none, so the list never collapses while the operator types.
// rows are indexes into m.files, best match first. The path is the name and its
// directory is the dim hint, at the column the tree fixed.
//
// The list is windowed here and not by pickerBlock: it is the one list that can
// hold thousands of rows, and the block only ever paints the ones the body has.
// start and visible are the same window listWindow gives the block, so the rows
// built and the rows painted are the same rows.
func (m *model) fileRows(width int, rows []int, start, visible int) [][]segment.Seg {
	// A tree still being read, or one that failed under a token the operator
	// left on the line, has no rows to show and no answer to give. The list says
	// what it is doing rather than claiming a query matched nothing.
	switch {
	case m.filesReading:
		return [][]segment.Seg{m.pickerNoteRow(width, "reading the files")}
	case !m.filesDone:
		return [][]segment.Seg{m.pickerNoteRow(width, "reading the files")}
	case m.filesErr != nil:
		return [][]segment.Seg{m.pickerNoteRow(width, "no files to list")}
	}
	if len(rows) == 0 {
		return [][]segment.Seg{m.pickerNoteRow(width, "no file matches")}
	}
	start = min(max(start, 0), len(rows))
	end := min(start+visible, len(rows))
	col := m.fileCol(width)
	sel := m.filePickSel(rows)
	out := make([][]segment.Seg, 0, end-start+1)
	for i := start; i < end; i++ {
		p := m.files[rows[i]]
		out = append(out, rowWithHint(width, p, fileDir(p), col, i == sel))
	}
	// The hidden candidates are named once, under the rows, in the same dim row a
	// list that matches nothing uses. A list that silently left a file out would
	// lie about the tree, and the operator would have no way to know the file
	// they were looking for is there and simply unpickable.
	if m.filesDropped > 0 {
		out = append(out, m.pickerNoteRow(width, droppedNote(m.filesDropped)))
	}
	return out
}

// droppedNote is how many candidates the line cannot carry, in one short row: a
// narrow pane clips a long sentence, so the count and the reason lead.
func droppedNote(n int) string {
	if n == 1 {
		return "1 path with a space not listed"
	}
	return fmt.Sprintf("%d paths with spaces not listed", n)
}

// fileCol is the width the path column paints at: the widest path in the tree,
// capped so a deep path cannot push the hint off a narrow pane. The cap depends
// on the pane and not on the query, so the column still holds still while the
// operator types. A path past the cap is clipped, which is the only thing a
// narrow pane can do with it, and the hint it leaves room for is what tells two
// files of the same name apart.
func (m *model) fileCol(width int) int {
	return min(m.filesCol, max(width*2/3, 12))
}
