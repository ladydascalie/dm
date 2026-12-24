package sinview

// The paste path: a large paste becomes one placeholder rune in the line, and
// the block behind it lives in a store beside the prompt. The line stays
// `prompt []rune`, so every caret, wrap, delete and word rule keeps working on
// rune indexes and a caret can never land inside a block.
//
// A placeholder rune is one rune of the Unicode private use plane 15, base plus
// the entry's index. A rune in that range is a placeholder only when it names an
// entry that exists in the store: anything else is ordinary text, so a typed
// rune there is the text it is.

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// pasteRunes is the threshold. A block of more than this many runes becomes a
// placeholder. 512 runes is one row of a wide pane, cheap to wrap, and a block
// larger than that is never read in the field: what the operator needs from a
// big paste is that it is there, not that every rune of it paints.
const pasteRunes = 512

// placeholderBase is the first placeholder rune. Plane 15 is private use, so no
// font, no terminal and no model text produces a rune there by accident.
const placeholderBase = 0xF0000

// pasteBlock is one stored block: the text itself, and the label it paints as.
// The label is built once at insert, so a frame costs one lookup per placeholder
// and never a count over the block.
type pasteBlock struct {
	body  string
	label string
}

// newPasteBlock stores a block and the label the line paints for it.
func newPasteBlock(body string) pasteBlock {
	return pasteBlock{body: body, label: fmt.Sprintf("[pasted %d characters]", utf8.RuneCountInString(body))}
}

// placeholderBlock returns the block a placeholder rune names. ok is false for
// any other rune, including one in plane 15 with no entry behind it: a typed
// rune there is plain text.
func placeholderBlock(store []pasteBlock, r rune) (pasteBlock, bool) {
	if r < placeholderBase {
		return pasteBlock{}, false
	}
	i := int(r - placeholderBase)
	if i >= len(store) {
		return pasteBlock{}, false
	}
	return store[i], true
}

// paintRune is one rune of the line as it paints: a placeholder is its label,
// any other rune is itself. A label is one unit, so a block never paints on more
// than one row.
func paintRune(store []pasteBlock, r rune) string {
	if b, ok := placeholderBlock(store, r); ok {
		return b.label
	}
	return string(r)
}

// paintRunes is a span of the line as it paints.
func paintRunes(store []pasteBlock, rs []rune) string {
	plain := true
	for _, r := range rs {
		if _, ok := placeholderBlock(store, r); ok {
			plain = false
			break
		}
	}
	if plain {
		return string(rs)
	}
	out := make([]rune, 0, len(rs))
	for _, r := range rs {
		out = append(out, []rune(paintRune(store, r))...)
	}
	return string(out)
}

// paintedLen is how many painted runes the line's first n runes come to. It is
// n itself when the span holds no placeholder, which is what keeps the mention
// accent on plain text where it always was.
func paintedLen(store []pasteBlock, prompt []rune, n int) int {
	n = min(max(n, 0), len(prompt))
	total := 0
	for _, r := range prompt[:n] {
		total += utf8.RuneCountInString(paintRune(store, r))
	}
	return total
}

// paintedMention is a mention span carried from line runes into painted runes,
// because the accent is laid on the row's painted text.
func paintedMention(store []pasteBlock, prompt []rune, span mention) mention {
	return mention{
		start: paintedLen(store, prompt, span.start),
		end:   paintedLen(store, prompt, span.end),
		query: span.query,
	}
}

// promptText is the line as the rest of the program reads it: every placeholder
// spliced back to its block, byte for byte. Every door out of the view goes
// through it, so the model, the log, the history and the queued strip see real
// text and never a placeholder rune.
func (m *model) promptText() string {
	return expandRunes(m.pastes, m.prompt)
}

// expandRunes is a span of the line with every placeholder spliced back to its
// block, byte for byte. It is the send-side twin of paintRunes: paintRunes puts
// the label on the screen, expandRunes puts the block in the text that leaves
// the view.
func expandRunes(store []pasteBlock, rs []rune) string {
	plain := true
	for _, r := range rs {
		if _, ok := placeholderBlock(store, r); ok {
			plain = false
			break
		}
	}
	if plain {
		return string(rs)
	}
	var b strings.Builder
	for _, r := range rs {
		if blk, ok := placeholderBlock(store, r); ok {
			b.WriteString(blk.body)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// paintedText is the line as the frame shows it: every placeholder as its
// label. The pickers and the mention read this rather than the raw runes, so
// they agree with setInput about what the line says.
func (m *model) paintedText() string {
	return paintRunes(m.pastes, m.prompt)
}

// sendText is the line as the provider reads it. The trim takes whitespace off
// the line's own runes, never off a block: a placeholder is not typed text, so a
// block that starts or ends with a space keeps every byte it was pasted with.
func (m *model) sendText() string {
	lo, hi := 0, len(m.prompt)
	for lo < hi && unicode.IsSpace(m.prompt[lo]) {
		lo++
	}
	for hi > lo && unicode.IsSpace(m.prompt[hi-1]) {
		hi--
	}
	return expandRunes(m.pastes, m.prompt[lo:hi])
}

// compactPastes drops every store entry the line no longer names, and rewrites
// the surviving runes to their new indexes. An entry deleted off the line is
// freed here, so 200 paste-and-backspace rounds hold no bytes at all. Two runes
// naming one entry share the surviving copy.
func (m *model) compactPastes() {
	if len(m.pastes) == 0 {
		return
	}
	kept := make([]pasteBlock, 0, len(m.pastes))
	seen := map[int]rune{}
	for _, r := range m.prompt {
		if r < placeholderBase {
			continue
		}
		old := int(r - placeholderBase)
		if old >= len(m.pastes) {
			continue
		}
		if _, ok := seen[old]; ok {
			continue
		}
		seen[old] = placeholderBase + rune(len(kept))
		kept = append(kept, m.pastes[old])
	}
	if len(kept) == len(m.pastes) {
		renamed := true
		for old, r := range seen {
			if r == placeholderBase+rune(old) {
				continue
			}
			renamed = false
			break
		}
		if renamed {
			return
		}
	}
	for i, r := range m.prompt {
		if r < placeholderBase {
			continue
		}
		if n, ok := seen[int(r-placeholderBase)]; ok {
			m.prompt[i] = n
		}
	}
	m.pastes = kept
}

// insertRunes splices rs into the line at the caret in one move. A paste is one
// insert and not a rune-by-rune walk, so a block below the threshold costs one
// copy of the line.
func (m *model) insertRunes(rs []rune) {
	out := make([]rune, 0, len(m.prompt)+len(rs))
	out = append(out, m.prompt[:m.caret]...)
	out = append(out, rs...)
	out = append(out, m.prompt[m.caret:]...)
	m.prompt = out
	m.caret += len(rs)
}

// pasteText takes one bracketed paste. A block over pasteRunes runes becomes one
// placeholder rune and one store entry, so the line stays short and the frame's
// cost does not follow the block's length. A block at or below the threshold is
// inserted literally, exactly as typed text.
func (m *model) pasteText(body string) {
	if utf8.RuneCountInString(body) > pasteRunes {
		m.pastes = append(m.pastes, newPasteBlock(body))
		m.insertRunes([]rune{placeholderBase + rune(len(m.pastes)-1)})
		return
	}
	m.insertRunes([]rune(body))
}

// applyEdited is the editor's returned text as the line holds it. A text over
// the threshold becomes one fresh placeholder, and the old store is dropped
// whole: the editor rewrote the line, so an old entry has no rune left to answer
// for and reconciling one against the other would be a guess.
func (m *model) applyEdited(text string) {
	m.pastes = nil
	if utf8.RuneCountInString(text) > pasteRunes {
		m.pastes = append(m.pastes, newPasteBlock(text))
		m.setInput(string([]rune{placeholderBase}), 1)
		return
	}
	m.setInput(text, len([]rune(text)))
}
