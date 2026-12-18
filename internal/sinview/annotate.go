package sinview

// The annotate mode: the last settled answer is selected over, and one comment
// can be attached to a byte range of it. This file opens the mode, moves the
// selection, keeps the comment list, and sends the whole list as one user turn.
//
// The selection is a byte range into the target's own content, never a painted
// column, so the same selection survives a rewrap at another width.

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dm/internal/cells"
	"dm/internal/segment"
	"dm/internal/theme"
	"dm/internal/tui"
)

// annotation is one comment on a byte range of one record's answer.
type annotation struct {
	Seq        int
	Start, End int
	Note       string
}

// isWordRune says whether r is part of a word. A word is kept simple: a run of
// letters, digits or underscore. Punctuation and spaces break it.
func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// wordAt is the byte range of the word that holds the byte offset at. A byte on
// a rune that is not a word rune is a rune of its own, so a click on punctuation
// or on a space selects the rune it sits on and never nothing.
//
// Every motion and the click path call this one helper, so the word the
// keyboard selects and the word the pointer selects cannot disagree.
func wordAt(text string, at int) (start, end int) {
	if text == "" {
		return 0, 0
	}
	at = runeStart(text, at)
	if at >= len(text) {
		// A byte past the text names the last rune, so a click on the edge of
		// the answer still selects something.
		at = prevRune(text, len(text))
	}
	r, n := utf8.DecodeRuneInString(text[at:])
	if !isWordRune(r) {
		return at, at + n
	}
	start = at
	for start > 0 {
		pr, pn := utf8.DecodeLastRuneInString(text[:start])
		if !isWordRune(pr) {
			break
		}
		start -= pn
	}
	end = at
	for end < len(text) {
		r, n := utf8.DecodeRuneInString(text[end:])
		if !isWordRune(r) {
			break
		}
		end += n
	}
	return start, end
}

// firstWord is the byte range of the first run of word runes in text. A text
// holding no word rune answers its first rune, so the mode always opens on
// something the operator can see.
func firstWord(text string) (start, end int) {
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if isWordRune(r) {
			return wordAt(text, i)
		}
		i += n
	}
	if text == "" {
		return 0, 0
	}
	_, n := utf8.DecodeRuneInString(text)
	return 0, n
}

// nextWordEnd is the end of the next word after the byte offset from, and from
// itself when no word follows. It is the w motion: a selection that ends at
// from extends to the word the operator is stepping onto.
func nextWordEnd(text string, from int) int {
	for i := runeStart(text, from); i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if isWordRune(r) {
			_, end := wordAt(text, i)
			return end
		}
		i += n
	}
	return from
}

// prevWordSpan is the b motion, the mirror of w: the whole selection moves to
// the word before the one it ends on, and stays exactly where it is when no such
// word exists. A selection is a run of whole words after any w, so b drops the
// last word and lands on the one before it, and a selection of one word at the
// head of the answer does not move.
func prevWordSpan(text string, start, end int) (int, int) {
	if s, e, ok := prevWord(text, end); ok {
		return s, e
	}
	return start, end
}

// prevWord is the byte range of the word before the one the byte offset at
// lands in, and false when the text holds no earlier word. A byte offset inside
// a word counts as that word, so the answer is the word before it.
func prevWord(text string, at int) (start, end int, ok bool) {
	i := runeStart(text, at)
	// Past the runes that end the word at holds.
	for i > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:i])
		if isWordRune(r) {
			break
		}
		i -= n
	}
	// Past that word itself.
	for i > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:i])
		if !isWordRune(r) {
			break
		}
		i -= n
	}
	// Onto the word before it.
	for i > 0 {
		r, n := utf8.DecodeLastRuneInString(text[:i])
		if isWordRune(r) {
			s, e := wordAt(text, i-n)
			return s, e, true
		}
		i -= n
	}
	return 0, 0, false
}

// wordEndAt is the e motion: the end of the word the byte offset at lands in. An
// offset that already ends a word, with a word rune just behind it, is the answer
// itself, so pressing e twice stays put instead of walking on.
func wordEndAt(text string, at int) int {
	at = runeStart(text, at)
	if at >= len(text) {
		return len(text)
	}
	r, _ := utf8.DecodeRuneInString(text[at:])
	if !isWordRune(r) && at > 0 {
		pr, _ := utf8.DecodeLastRuneInString(text[:at])
		if isWordRune(pr) {
			return at
		}
	}
	if !isWordRune(r) {
		return at
	}
	_, end := wordAt(text, at)
	return end
}

// runeStart walks a byte offset back to the start of the rune it sits in, so a
// click on any byte of a multi-byte rune names that rune.
func runeStart(text string, at int) int {
	at = min(max(at, 0), len(text))
	for at > 0 && at < len(text) && !utf8.RuneStart(text[at]) {
		at--
	}
	return at
}

// nextRune is the byte offset of the rune after the one at, and len(text) when
// at is already at the end.
func nextRune(text string, at int) int {
	at = runeStart(text, at)
	if at >= len(text) {
		return len(text)
	}
	_, n := utf8.DecodeRuneInString(text[at:])
	return at + n
}

// prevRune is the byte offset of the rune before the one at, and 0 when at is
// already at the start.
func prevRune(text string, at int) int {
	at = min(max(at, 0), len(text))
	if at == 0 {
		return 0
	}
	_, n := utf8.DecodeLastRuneInString(text[:at])
	return at - n
}

// openAnnotate opens the mode on the last settled answer, with its first word
// selected.
func (m *model) openAnnotate() {
	if m.annotate {
		m.notice, m.noticeErr = "annotate is already open", true
		return
	}
	seq, text, ok := m.lastAnswer()
	if !ok {
		m.notice, m.noticeErr = "no answer to annotate", true
		return
	}
	m.beginAnnotate(seq, text)
}

// anDoublePress is how soon a second left press on the same word counts as the
// double press that opens the mode. It is the window the rail's rename uses, so
// one gesture means the same thing in both places.
const anDoublePress = 400 * time.Millisecond

// isAnnotateDoubleClick records a left press on one word of the last answer and
// reports whether it lands within anDoublePress of the previous press on that
// same word. One word and not one cell, because a double click on a long word
// can land on two of its cells. A press that pairs spends both, so a third
// press arms a fresh pair.
//
// The window is read off m.clock(), so a test pins the instant and steps it
// rather than racing the wall clock.
func (m *model) isAnnotateDoubleClick(seq, start, end int) bool {
	now := m.clock()
	double := !m.anPressAt.IsZero() && m.anPressSeq == seq &&
		m.anPressStart == start && m.anPressEnd == end &&
		now.Sub(m.anPressAt) <= anDoublePress
	if double {
		m.clearAnPress()
	} else {
		m.anPressAt, m.anPressSeq = now, seq
		m.anPressStart, m.anPressEnd = start, end
	}
	return double
}

// clearAnPress forgets the last press, so the next one arms a fresh pair.
func (m *model) clearAnPress() {
	m.anPressAt = time.Time{}
	m.anPressSeq, m.anPressStart, m.anPressEnd = noOrigin, 0, 0
}

// beginAnnotate opens the mode on one record's answer with its first word
// selected, and clears whatever the last mode left behind.
func (m *model) beginAnnotate(seq int, text string) {
	m.annotate = true
	m.anSeq, m.anText = seq, text
	m.anStart, m.anEnd = firstWord(text)
	m.anEditing = false
	m.anList = nil
	m.prompt, m.caret = nil, 0
	m.notice, m.noticeErr = "", false
	m.clearAnPress()
}

// closeAnnotate leaves the mode and drops the comments with it.
func (m *model) closeAnnotate() {
	m.annotate, m.anEditing = false, false
	m.anSeq, m.anText = noOrigin, ""
	m.anStart, m.anEnd = 0, 0
	m.anList = nil
	m.prompt, m.caret = nil, 0
	m.clearAnPress()
}

// lastAnswer is the record the annotate mode targets: the last assistant answer
// in the log whose content is not blank.
//
// The answer streaming now (m.live) is not a target. It has no record and no
// Seq yet, so a comment on it could not be anchored to anything, and the
// selection would move under the operator as the next chunk arrived. Do not
// widen this to m.live.
func (m *model) lastAnswer() (seq int, text string, ok bool) {
	if m.log == nil {
		return 0, "", false
	}
	recs := m.log.Transcript()
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		if r.Kind != "msg" || r.Msg == nil || r.Msg.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(r.Msg.Content) == "" {
			continue
		}
		return r.Seq, r.Msg.Content, true
	}
	return 0, "", false
}

// annotateKey applies one key while the annotate mode is open. The motions are
// the whole vocabulary, so every key this switch does not name is swallowed: a
// stray rune must not fall into the prompt line.
func (m *model) annotateKey(k tui.Key) []tui.Cmd {
	if m.anEditing {
		switch k.Name {
		case "enter":
			m.commitAnnotation()
		case "esc":
			m.abandonAnnotation()
		default:
			// The comment is a line like any other, so the operator's own line
			// keys write it. Everything else is swallowed, including the
			// motions: while the comment is being written, w is a letter.
			if editsLine(k) {
				m.typeKey(k)
			}
		}
		return nil
	}
	switch k.Name {
	case "w":
		m.anEnd = nextWordEnd(m.anText, m.anEnd)
	case "b":
		m.anStart, m.anEnd = prevWordSpan(m.anText, m.anStart, m.anEnd)
	case "h":
		m.anEnd = max(m.anStart, prevRune(m.anText, m.anEnd))
	case "l":
		m.anEnd = min(len(m.anText), nextRune(m.anText, m.anEnd))
	case "e":
		m.anEnd = wordEndAt(m.anText, m.anEnd)
	case "enter":
		// The comment is opened on an empty line, so nothing typed before the
		// mode reached it.
		m.anEditing = true
		m.prompt, m.caret = nil, 0
		m.notice, m.noticeErr = "", false
	case "ctrl+d":
		m.dropAnnotation()
	case "esc":
		m.closeAnnotate()
	case "ctrl+s":
		return m.sendAnnotations()
	}
	return nil
}

// sendAnnotations sends every comment as one user turn and leaves the mode. An
// empty list has nothing to say, so it says so and the mode stays open; a turn
// in flight refuses with the frame's own busy wording, because a bulk line must
// never steer the turn the operator is watching.
func (m *model) sendAnnotations() []tui.Cmd {
	if len(m.anList) == 0 {
		m.notice, m.noticeErr = "nothing to send: comment on a selection first", true
		return nil
	}
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return nil
	}
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	// The payload is built before the mode closes: the comments and the text
	// they quote are the mode's own, and leaving drops both.
	cmds := m.send(annotatePayload(m.anList, m.anText, m.anSeq))
	m.closeAnnotate()
	return cmds
}

// anQuoteCut is how many runes one quoted span may hold, the ellipsis included.
// A longer span is cut so the last rune is the ellipsis and the turn stays
// readable.
const anQuoteCut = 200

// annotatePayload is the turn the annotate mode sends: a heading, then one
// numbered entry per comment, a blank line between two entries and none after
// the last.
//
// A quote is the record's own bytes from Start to End, every newline turned into
// one space, and cut at anQuoteCut runes with an ellipsis as the last rune. The
// comment is verbatim on the line below, indented two spaces, and a comment with
// newlines keeps every one of them at that indent.
func annotatePayload(list []annotation, text string, seq int) string {
	var b strings.Builder
	b.WriteString("Annotating your last answer:")
	for i, a := range list {
		b.WriteString("\n\n")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(". \"")
		b.WriteString(quoteSpan(a, text, seq))
		b.WriteString("\"\n")
		b.WriteString(indentComment(a.Note))
	}
	return b.String()
}

// quoteSpan is one annotation's quoted words. The offsets index the record's
// content as the mode read it, so a comment on another record quotes nothing
// rather than another answer's bytes.
func quoteSpan(a annotation, text string, seq int) string {
	if a.Seq != seq || a.Start < 0 || a.End > len(text) || a.Start >= a.End {
		return ""
	}
	quote := strings.ReplaceAll(text[a.Start:a.End], "\n", " ")
	r := []rune(quote)
	if len(r) > anQuoteCut {
		r = append(r[:anQuoteCut-1], '…')
	}
	return string(r)
}

// indentComment puts one comment under its quote, two spaces in, every line of
// it.
func indentComment(note string) string {
	lines := strings.Split(strings.TrimRight(note, "\n"), "\n")
	for i, line := range lines {
		lines[i] = "  " + line
	}
	return strings.Join(lines, "\n")
}

// commitAnnotation keeps the written comment against the current selection. An
// empty comment and an empty selection are both refused, and the operator stays
// editing: a keystroke that threw the words away would lose them, and a comment
// on no rune would send a quote of nothing.
func (m *model) commitAnnotation() {
	if m.anStart >= m.anEnd {
		m.notice, m.noticeErr = "an empty selection is not an annotation", true
		return
	}
	note := strings.TrimSpace(string(m.prompt))
	if note == "" {
		m.notice, m.noticeErr = "an empty comment is not an annotation", true
		return
	}
	m.anList = append(m.anList, annotation{
		Seq:   m.anSeq,
		Start: m.anStart,
		End:   m.anEnd,
		Note:  note,
	})
	m.anEditing = false
	m.prompt, m.caret = nil, 0
	m.notice, m.noticeErr = "", false
}

// abandonAnnotation drops the half-written comment and keeps the selection
// exactly where it was, so the operator can write another one.
func (m *model) abandonAnnotation() {
	m.anEditing = false
	m.prompt, m.caret = nil, 0
	m.notice, m.noticeErr = "", false
}

// dropAnnotation removes the comment whose range covers the current selection,
// and the last comment when none does. An empty list is not a notice: there was
// nothing to drop and the operator did not ask for a report.
func (m *model) dropAnnotation() {
	if len(m.anList) == 0 {
		return
	}
	at := len(m.anList) - 1
	for i, a := range m.anList {
		if a.Start <= m.anStart && a.End >= m.anEnd {
			at = i
			break
		}
	}
	m.anList = append(m.anList[:at], m.anList[at+1:]...)
	m.notice, m.noticeErr = "annotation dropped", false
}

// selectionCover says how much of one painted span the annotate selection
// covers: the byte offsets inside the span's own text, and whether it covers
// any of it. A span with no source rune, and a row from another record, are
// never selected.
func (m *model) selectionCover(seq int, src int, text string) (from, to int, ok bool) {
	if !m.annotate || seq != m.anSeq || src == noOrigin || m.anStart >= m.anEnd {
		return 0, 0, false
	}
	start, end := max(src, m.anStart), min(src+len(text), m.anEnd)
	if start >= end {
		return 0, 0, false
	}
	return start - src, end - src, true
}

// selGround is the ground the annotate selection paints with: the bar accent,
// so the band reads at 9.29:1 against the rail ground. The rail's focus ground
// was the first choice and measured 1.12:1, which the operator could not see.
func selGround() theme.RGB {
	return th.Palette.BarAccent
}

// selInk is the text colour on the selection band: the rail ground, which is
// the only role that holds 4.5:1 on the accent. A selected span keeps its weight
// and slant, and trades its role colour for the band's one ink.
func selInk() theme.RGB {
	return th.Palette.RailBG
}

// annotateStripTexts are the two lines the annotate strip paints over the
// prompt. The editing line names the keys a written comment answers, and the
// selecting line names the count and every key the mode answers.
const (
	anEditHint    = "enter keeps it, esc drops it"
	anSelectHint  = "/annotate  w b h l e  enter comment  ctrl+d drop  ctrl+s send  esc leave"
	anSelectParts = 5
)

// anStripRow is the annotate strip just above the prompt. While the comment is
// being written it quotes the selection and names the two keys that settle it;
// while the selection is being moved it names the count and the keys. The row
// comes from the layout, so it never overlaps the header, the transcript or the
// footer, and a narrow frame drops hints from the tail rather than clipping one
// in half.
func (m *model) anStripRow(l layout) []segment.Seg {
	if l.width <= 0 {
		return nil
	}
	var segs []segment.Seg
	if m.anEditing {
		quote := `"` + strings.Join(strings.Fields(m.anText[m.anStart:min(m.anEnd, len(m.anText))]), " ") + `"`
		hint := anEditHint
		// The hint is the part the operator cannot guess, so it keeps its cells
		// and the quote is cut to what is left. A frame too narrow for the hint
		// alone elides it rather than cutting a word in half.
		room := l.width - cells.Cells(hint) - 2
		if room < cells.Cells(cells.Ellipsis) {
			if cells.Cells(hint) > l.width {
				hint = cells.Elide(hint, l.width)
			}
			segs = []segment.Seg{{Text: hint, FG: th.Palette.RailDim, BG: th.Palette.RailBG}}
		} else {
			segs = []segment.Seg{
				{Text: cells.Elide(quote, room), FG: th.Palette.BarAccent, BG: th.Palette.RailBG},
				{Text: "  ", FG: th.Palette.RailDim, BG: th.Palette.RailBG},
				{Text: hint, FG: th.Palette.RailDim, BG: th.Palette.RailBG},
			}
		}
	} else {
		count := plural(len(m.anList), "annotation", "annotations")
		// The hints drop from the tail, whole, so a narrow pane says fewer
		// things and never half of one. A frame too narrow for the count
		// elides it rather than cutting it in half.
		parts := strings.SplitN(anSelectHint, "  ", anSelectParts)
		room := l.width - cells.Cells(count)
		if room < 0 {
			segs = []segment.Seg{{
				Text: cells.Elide(count, l.width),
				FG:   th.Palette.BarAccent,
				BG:   th.Palette.RailBG,
			}}
		} else {
			segs = append(segs, segment.Seg{
				Text: count,
				FG:   th.Palette.BarAccent,
				BG:   th.Palette.RailBG,
			})
			for _, p := range parts {
				if cells.Cells(p)+2 > room {
					break
				}
				segs = append(segs, segment.Seg{
					Text: "  " + p,
					FG:   th.Palette.RailDim,
					BG:   th.Palette.RailBG,
				})
				room -= cells.Cells(p) + 2
			}
		}
	}
	if pad := l.width - segment.SegCells(segs); pad > 0 {
		segs = append(segs, segment.Seg{
			Text: strings.Repeat(" ", pad),
			FG:   th.Palette.RailBG,
			BG:   th.Palette.RailBG,
		})
	}
	return m.row(l, segs)
}

// plural names a count with its noun, singular at one.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
