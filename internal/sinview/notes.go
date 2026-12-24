package sinview

// The notes column: a side panel on the right of the frame over the workspace's
// own note files. It is a glance and a pickup, not a place: the line is its
// filter, enter pastes one whole note back into the line, ctrl+n posts a fresh
// note to $EDITOR, ctrl+d removes the selected note, ctrl+e edits it, and esc
// puts the line back the way it was.
//
// The store is internal/sin's, the notes live outside the state tree the pruner
// walks, and the view holds no path it could compute: the directory is read from
// the run's state root and workspace on open, the way the model picker reads its
// agent.

import (
	"os"
	"strconv"
	"strings"
	"time"

	"dm/internal/markdown"
	"dm/internal/palette"
	"dm/internal/segment"
	"dm/internal/sin"
	"dm/internal/theme"
	"dm/internal/tui"
)

// The column's geometry. The floor is the narrowest column a title reads in,
// the share is a third of the frame, and the cap keeps the conversation the
// wider half of a big pane. notesMinCols is the narrowest frame that opens the
// column at all: below it the column would be a sliver and the conversation a
// strip, so the door refuses with one notice and opens nothing.
const (
	notesMinCols = 60
	notesColMin  = 20
	notesColMax  = 36
)

// notesCols is the column's width in cells: min(max(cols/3, 20), 36). One cell
// of gap sits between it and the main content, and the main content is clipped
// to what is left, never re-wrapped.
func (m *model) notesCols() int {
	return min(max(m.cols/3, notesColMin), notesColMax)
}

// notesHeadText is the column's header: how many notes there are and the keys
// that reach them. It is one string so its width is measured once and clipped
// whole on a narrow column.
func (m *model) notesHeadText() string {
	return "notes " + strconv.Itoa(len(m.notes)) + " · enter insert · ctrl+n new · esc close"
}

// canOpenNotes is the one gate both doors into the column ask: /notes and alt+n.
// A frame under notesMinCols is refused here so the column never paints a
// sliver, and a frame with no state root or workspace has nowhere to read notes
// from.
func (m *model) canOpenNotes() (string, bool) {
	if m.cols < notesMinCols {
		return "notes: the frame is under " + strconv.Itoa(notesMinCols) + " columns", false
	}
	if m.stateRoot == "" || m.workspace == "" {
		return "notes: no state root or workspace", false
	}
	return "", true
}

// notesHidden says the column is open on a frame too narrow to paint it. The
// floor is the paint's own rule and not only the door's: a resize can bring the
// frame under 60 columns while the column is open, and a column painted on a
// 20 cell frame would push every row past the edge. The column stands down and
// the footer says so, rather than the frame quietly lying about how wide it is.
func (m *model) notesHidden() bool {
	return m.notesOpen && m.cols < notesMinCols
}

// toggleNotes is the door both the command and the key open. It closes an open
// column and opens a closed one.
func (m *model) toggleNotes() []tui.Cmd {
	if m.notesOpen {
		m.closeNotes()
		return nil
	}
	return m.openNotes()
}

// openNotes opens the column on the workspace's notes. The list is read here,
// once: the filter narrows the rows already read and costs no second pass over
// the disk.
//
// A line already in the field is held aside and put back when the column closes,
// the way the model picker holds one: the field is where a message to the model
// lives and the line here is a search.
func (m *model) openNotes() []tui.Cmd {
	if why, ok := m.canOpenNotes(); !ok {
		m.notice, m.noticeErr = why, true
		return nil
	}
	dir, err := sin.NotesRoot(m.stateRoot, m.workspace)
	if err != nil {
		m.notice, m.noticeErr = "notes: "+err.Error(), true
		return nil
	}
	// The line is held whole: the runes, the caret, and the paste blocks those
	// runes name. Holding the text alone would leave a placeholder rune with no
	// block behind it, so the line would come back as a private use rune the
	// operator cannot read and the block would be gone. The filter line starts
	// on a store of its own, so a paste typed into the filter is dropped when the
	// column closes and never takes the held block's index.
	m.notesHeld = append([]rune(nil), m.prompt...)
	m.notesHeldPastes = append([]pasteBlock(nil), m.pastes...)
	m.notesHeldCaret = m.caret
	m.prompt, m.caret, m.pastes = nil, 0, nil
	m.notesOpen = true
	m.notesDir = dir
	m.notes = sin.ListNotes(dir)
	m.notesSel, m.notesQuery = 0, ""
	m.notice, m.noticeErr = "", false
	return nil
}

// closeNotes puts the frame back: the column goes, the held line returns at the
// caret it was taken from, and the rows are dropped so the next open reads the
// disk again.
func (m *model) closeNotes() {
	m.notesOpen = false
	m.notes, m.notesDir = nil, ""
	m.notesSel, m.notesQuery = 0, ""
	// The runes and the blocks come back together, so a placeholder the line
	// held before the column opened is a placeholder again and not an orphan
	// rune. The caret lands where it was taken from.
	m.prompt = append([]rune(nil), m.notesHeld...)
	m.pastes = append([]pasteBlock(nil), m.notesHeldPastes...)
	m.caret = min(max(m.notesHeldCaret, 0), len(m.prompt))
	m.notesHeld, m.notesHeldPastes, m.notesHeldCaret = nil, nil, 0
}

// notesKey is the column's own key rule while it is open: up and down move, enter
// inserts the selected note, ctrl+n opens a fresh one, ctrl+d deletes the selected
// note, ctrl+e edits it, esc closes, and every other key edits the line, which is
// the filter. Nothing here can start a turn, queue a line or run a command.
func (m *model) notesKey(k tui.Key) []tui.Cmd {
	rows := m.notesSettle()
	sel := selIn(rows, m.notesSel)
	switch k.Name {
	case "up":
		if sel > 0 {
			m.notesSel = sel - 1
		}
		return nil
	case "down":
		if sel < len(rows)-1 {
			m.notesSel = sel + 1
		}
		return nil
	case "enter":
		m.insertNote()
		return nil
	case "ctrl+n":
		return m.freshNote()
	case "ctrl+d":
		m.deleteNote()
		return nil
	case "ctrl+e":
		return m.editNote()
	case "esc", "alt+n":
		m.closeNotes()
		return nil
	}
	// The same rule every other list keeps: the line is the filter, ctrl+x drops
	// the attachments, and every other key does nothing at all.
	if k.Name == "ctrl+x" {
		m.clearImages()
		return nil
	}
	if !editsLine(k) {
		return nil
	}
	m.typeKey(k)
	return nil
}

// noteOptions is the notes as the palette's filter takes them: the title alone,
// which is the only thing the column shows.
func (m *model) noteOptions() []palette.Command {
	out := make([]palette.Command, len(m.notes))
	for i, n := range m.notes {
		out[i] = palette.Command{Name: n.Title}
	}
	return out
}

// noteRows is the rows the filter keeps, as indexes into m.notes, best match
// first and the store's own order for an empty query.
func (m *model) noteRows() []int {
	return palette.Filter(m.noteOptions(), m.paintedText())
}

// notesSettle records the selection for the query the line holds now, so a
// changed query starts again on the best match and a shorter list keeps the
// selection inside it. The rows come back for the caller to use. It runs on a
// key and never on a paint: paint changes no state.
func (m *model) notesSettle() []int {
	rows := m.noteRows()
	q := m.paintedText()
	if q != m.notesQuery {
		m.notesSel, m.notesQuery = 0, q
	}
	if len(rows) == 0 {
		m.notesSel = 0
	} else {
		m.notesSel = min(max(m.notesSel, 0), len(rows)-1)
	}
	return rows
}

// insertNote takes the selected note into the line. The note is read fresh from
// disk, never from the listing, so a file another program changed since the
// column opened pastes what it holds now. A read that fails is one error notice,
// the column stays open and nothing is inserted.
//
// The held line comes back first, at its own caret, and the note is pasted there
// through pasteText: a note over pasteRunes folds to one placeholder, exactly as
// a bracketed paste of that size does.
func (m *model) insertNote() {
	rows := m.noteRows()
	if len(rows) == 0 {
		m.notice, m.noticeErr = "no note to insert", true
		return
	}
	n := m.notes[rows[selIn(rows, m.notesSel)]]
	text, err := sin.ReadNote(n.Path)
	if err != nil {
		m.notice, m.noticeErr = "note: "+err.Error(), true
		return
	}
	m.closeNotes()
	m.pasteText(text)
	m.notice, m.noticeErr = n.Title, false
}

// freshNote is ctrl+n: a fresh note in $EDITOR. The editor takes the terminal,
// so a turn in flight refuses it with the frame's own busy sentence. The path is
// named here and the file is the editor's to create: a note the operator walks
// away from leaves no empty file behind.
func (m *model) freshNote() []tui.Cmd {
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return nil
	}
	if m.notePath != "" {
		return nil
	}
	path := sin.FreshNotePath(m.notesDir, time.Now())
	m.notePath = path
	m.noteFresh = true
	m.notice, m.noticeErr = "", false
	return []tui.Cmd{{Exec: &tui.Exec{Args: editorArgs(path), Done: "note saved", Fail: "editor failed"}}}
}

// deleteNote is ctrl+d: remove the selected note's file, then read the list
// again. The selection is an index into the filtered rows, so the clamp uses
// those rows and not the whole store. A failed remove leaves the list alone.
func (m *model) deleteNote() {
	rows := m.noteRows()
	if len(rows) == 0 {
		m.notice, m.noticeErr = "no note to delete", true
		return
	}
	n := m.notes[rows[selIn(rows, m.notesSel)]]
	if err := os.Remove(n.Path); err != nil {
		m.notice, m.noticeErr = "delete: "+err.Error(), true
		return
	}
	m.reloadNotes()
	m.clampNotesSel()
	m.notice, m.noticeErr = "deleted "+n.Title, false
}

// editNote is ctrl+e: open the selected note's own file in $EDITOR. The return
// goes through applyNoteEdited, which reads the file and the list again. The
// fresh-note marker stays false so a failed editor cannot remove this file.
func (m *model) editNote() []tui.Cmd {
	rows := m.noteRows()
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return nil
	}
	if len(rows) == 0 {
		m.notice, m.noticeErr = "no note to edit", true
		return nil
	}
	if m.notePath != "" {
		return nil
	}
	n := m.notes[rows[selIn(rows, m.notesSel)]]
	m.notePath = n.Path
	m.noteFresh = false
	m.notice, m.noticeErr = "", false
	return []tui.Cmd{{Exec: &tui.Exec{Args: editorArgs(n.Path), Done: "note saved", Fail: "editor failed"}}}
}

// clampNotesSel keeps the selection inside the rows the current filter keeps
// after the store changes.
func (m *model) clampNotesSel() {
	rows := m.noteRows()
	if m.notesSel >= len(rows) {
		m.notesSel = max(len(rows)-1, 0)
	}
}

// applyNoteEdited is the note editor's return. The list is read again either
// way, so a note written by the editor joins the column and one deleted outside
// it leaves.
//
// A file the editor left empty is removed before the list is read, so no empty
// note joins the column. The same notice serves a fresh note and an edited one.
// A fresh path the editor never created gets that notice too, with nothing to
// remove. A note with text is the new selection, with the filter cleared so it
// is the row the operator sees.
func (m *model) applyNoteEdited(path string, n tui.Notice) {
	if n.Err != nil {
		// A fresh note is the editor's to clean up. An existing note is the
		// operator's file, so a failed editor must not remove it.
		if m.noteFresh {
			_ = os.Remove(path)
		}
		m.reloadNotes()
		m.notice, m.noticeErr = "editor: "+n.Err.Error(), true
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if m.noteFresh && os.IsNotExist(err) {
			// noteFresh records which door opened the editor, so this return
			// need not infer it from the path. A fresh path may still be absent
			// after an editor exits without writing; an existing note's absence
			// is a read failure instead.
			m.reloadNotes()
			m.clampNotesSel()
			m.notice, m.noticeErr = "note empty: removed", false
			return
		}
		// An unreadable file is not an emptied one. Leave it for the operator
		// and report the read failure instead of removing it.
		m.reloadNotes()
		m.notice, m.noticeErr = "note: "+err.Error(), true
		return
	}
	if strings.TrimSpace(string(b)) == "" {
		if err := os.Remove(path); err != nil {
			m.reloadNotes()
			m.clampNotesSel()
			m.notice, m.noticeErr = "note empty: "+err.Error(), true
			return
		}
		m.reloadNotes()
		m.clampNotesSel()
		m.notice, m.noticeErr = "note empty: removed", false
		return
	}
	m.reloadNotes()
	m.selectNote(path)
	m.notice, m.noticeErr = "note saved", false
}

// reloadNotes reads the workspace's notes again. It is a no-op with the column
// closed: there is no list on screen to refresh.
func (m *model) reloadNotes() {
	if !m.notesOpen {
		return
	}
	m.notes = sin.ListNotes(m.notesDir)
}

// selectNote puts the selection on one note and clears the filter, so the row
// the editor just wrote is the row the operator sees.
func (m *model) selectNote(path string) {
	m.setInput("", 0)
	m.notesQuery = ""
	for i, n := range m.notes {
		if n.Path == path {
			m.notesSel = i
			return
		}
	}
	m.notesSel = 0
}

// overlayNotes paints the column over the frame's rows: every row, the header
// and the footer included, so the column reads as a side panel and not as a
// block in the conversation. Each row's own runs are clipped to what the column
// leaves, one ground cell of gap, then the column row padded to the column's
// width. Nothing is re-wrapped and the layout is untouched: a closed column
// paints the frame it always painted.
func (m *model) overlayNotes(rows []rowRun) {
	// Below the floor the paint keeps the rule the door only asked: no column is
	// painted, so every row stays the width frame() built it at. The column is
	// still open, the footer says it is hidden, and a resize back over the floor
	// paints it again.
	if m.notesHidden() {
		return
	}
	col := m.notesCols()
	main := max(m.cols-col-1, 0)
	colRows := m.notesColRows(col, len(rows))
	for y := range rows {
		segs := segment.ClipSegs(rows[y].segs, main)
		if pad := main - segment.SegCells(segs); pad > 0 {
			segs = append(segs, ground(pad))
		}
		segs = append(segs, ground(1))
		segs = append(segs, colRows[y]...)
		rows[y].segs = segs
		// The caret is a cell the clip can cut away. Keep it only where it
		// survives, so the screen never runs past the column.
		if rows[y].caret >= main {
			rows[y].caret = -1
		}
	}
}

// notesColRows is the column's own rows: the header, the list, and ground under
// both to the frame's height. A notice takes the bottom row, because the
// footer's right-aligned notice would otherwise be clipped away by the overlay.
// The list is windowed to the rows left, sliding only as far as the selection
// needs, so the selected row is never dropped.
func (m *model) notesColRows(width, height int) [][]segment.Seg {
	out := make([][]segment.Seg, 0, height)
	if height <= 0 {
		return out
	}
	if height == 1 && m.notice != "" {
		return append(out, m.notesNoticeRow(width))
	}
	out = append(out, notesHeadRow(width, m.notesHeadText()))
	listRows := height - 1
	if m.notice != "" {
		listRows--
	}
	rows := m.noteRows()
	sel := selIn(rows, m.notesSel)
	switch {
	case listRows <= 0:
	case len(m.notes) == 0:
		out = append(out, notesNoteRow(width, "no notes yet"))
	case len(rows) == 0:
		out = append(out, notesNoteRow(width, "no note matches"))
	default:
		start, visible := listWindow(len(rows), listRows, sel)
		for i := start; i < start+visible; i++ {
			out = append(out, notesRow(width, m.notes[rows[i]].Title, i == sel))
		}
	}
	bottom := height
	if m.notice != "" {
		bottom--
	}
	for len(out) < bottom {
		out = append(out, []segment.Seg{ground(width)})
	}
	if m.notice != "" {
		out = append(out, m.notesNoticeRow(width))
	}
	return out[:height]
}

// notesNoticeRow paints the current notice on the column's bottom row. The ink
// matches the footer's: dim for a result, error red for a refusal or failure.
func (m *model) notesNoticeRow(width int) []segment.Seg {
	bg := th.Palette.RailBG
	fg := th.Palette.RailDim
	if m.noticeErr {
		fg = th.States["error"].Colour
	}
	text := segment.Elide(markdown.Sanitize(m.notice, 0), max(width-1, 1), th.Glyphs.Ellipsis)
	return padSegs([]segment.Seg{{Text: " " + text, FG: fg, BG: bg}}, width, bg)
}

// notesHeadRow paints the column's header: the count and the keys, in the
// header ink on the column's own ground.
func notesHeadRow(width int, text string) []segment.Seg {
	bg := th.Palette.RailBG
	segs := []segment.Seg{
		{Text: " " + segment.Elide(text, max(width-1, 1), th.Glyphs.Ellipsis), FG: th.Palette.RailHeader, BG: bg},
	}
	return padSegs(segs, width, bg)
}

// notesRow paints one note: a one-cell inset and its title, cut with the glyph
// set's ellipsis when it runs past the column. The selected row takes the focus
// ground and the accent name, the way every list marks a row.
func notesRow(width int, title string, selected bool) []segment.Seg {
	bg := th.Palette.RailBG
	fg := th.Palette.RailText
	if selected {
		bg = th.Palette.RailFocusBG
		fg = th.Palette.BarAccent
	}
	text := segment.Elide(title, max(width-1, 1), th.Glyphs.Ellipsis)
	segs := []segment.Seg{{Text: " " + text, FG: fg, BG: bg}}
	return padSegs(segs, width, bg)
}

// notesNoteRow is the column's one dim row for a store that is empty or a filter
// that keeps nothing, so the column never collapses to a blank.
func notesNoteRow(width int, text string) []segment.Seg {
	bg := th.Palette.RailBG
	segs := []segment.Seg{{Text: " " + text, FG: th.Palette.RailDim, BG: bg}}
	return padSegs(segs, width, bg)
}

// padSegs clips segs to width and fills the rest on bg, so a column row is
// exactly width cells wide and the frame stays cols cells wide row for row.
func padSegs(segs []segment.Seg, width int, bg theme.RGB) []segment.Seg {
	segs = segment.ClipSegs(segs, max(width, 0))
	if pad := width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{Text: strings.Repeat(" ", pad), FG: bg, BG: bg})
	}
	return segs
}
