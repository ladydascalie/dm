package markdown

// The tint layer: what each byte of a fenced code block is for, read off a
// chroma lexer. The brief lives in these files; this one only classifies.

import (
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// Tint is what a span of code is for, not how it looks. TintNone is code the
// renderer could not classify, or a language it has no lexer for.
type Tint int

const (
	TintNone Tint = iota
	TintKeyword
	TintType
	TintString
	TintNumber
	TintComment
	TintFunction
	TintOperator
	TintPunctuation
	TintConstant
	TintVariable
	TintDeleted
	TintInserted
	TintHeading
)

// String names the tint the way a failure reads.
func (t Tint) String() string {
	switch t {
	case TintKeyword:
		return "Keyword"
	case TintType:
		return "Type"
	case TintString:
		return "String"
	case TintNumber:
		return "Number"
	case TintComment:
		return "Comment"
	case TintFunction:
		return "Function"
	case TintOperator:
		return "Operator"
	case TintPunctuation:
		return "Punctuation"
	case TintConstant:
		return "Constant"
	case TintVariable:
		return "Variable"
	case TintDeleted:
		return "Deleted"
	case TintInserted:
		return "Inserted"
	case TintHeading:
		return "Heading"
	}
	return "None"
}

// tintCap is the largest fence the renderer will lex, in bytes. Lexing is
// linear but not free, and a frame's rows are cached per frame key, so a fence
// past the cap would pay for the lexer on every cache miss.
const tintCap = 64 << 10

// tintStepBudget is how long a single token may take to come out of a lexer.
// It is the wall clock half of the bound, and it is per token rather than per
// fence: a total budget has to be either shorter than a real fence (a 2000 line
// Go fence is 68 ms at 44 kB and 169 ms at 58 kB, python at the 64 KiB cap is
// 284 ms, and the same Go fence under -race is 2.5 s), or so long that it never
// fires. Measured here on 2026-12-18, the slowest single token over the whole
// chroma registry is 0.41 ms plain and 2.45 ms under -race, so 50 ms sits 20x
// above anything a real lexer does and cuts no normal fence. What it does catch
// is a lexer that gets stuck inside one match, which chroma itself only guards
// at 250 ms per regexp.
const tintStepBudget = 50 * time.Millisecond

// tintTokensPerByte and tintTokenSlack bound the tokens one fence may yield:
// tintTokensPerByte per byte of its source, plus tintTokenSlack. A real lexer
// emits under one token per byte, so a run past the ceiling is a lexer that does
// not terminate. chroma v2.27.0 ships a Jungle lexer whose iterator yields empty
// tokens for ever: five million of them carrying two bytes of value and advancing
// nowhere, which no clock can interrupt because the check only runs when a token
// returns. This count is the guard that holds, and it fires within microseconds.
const (
	tintTokensPerByte = 8
	tintTokenSlack    = 64
)

// blockText joins a code block's lines so the lexer sees the block the way it
// was written, one newline after every line, and reports where each line opens
// in the joined text. A lexer needs the whole block: a multi-line comment, a
// raw string and a heredoc carry state across a line.
func blockText(lines []blockLine) (string, []int) {
	at := make([]int, len(lines))
	var b strings.Builder
	for i, line := range lines {
		at[i] = b.Len()
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	return b.String(), at
}

// fenceTints is the Tint of every byte of a fence's joined code, or nil when
// the fence has none to give: an empty or unknown language, code past tintCap,
// a language no lexer holds, or a lexer that refused or panicked. A nil answer
// paints every rune TintNone.
func fenceTints(lang, text string) []Tint {
	if lang == "" || text == "" || len(text) > tintCap {
		return nil
	}
	// The lexer may fold a CRLF pair into one newline, which would shift every
	// token past it off its line, and sanitize drops a CR before it can paint.
	if strings.ContainsRune(text, '\r') {
		return nil
	}
	lex := lexers.Get(lang)
	if lex == nil {
		return nil
	}
	return lexTints(lex, text)
}

// lexTints runs one lexer over text and lays each token's tint on the bytes it
// covers. A lexer that refuses, panics, will not finish or will not stop gives
// nil, so a language can never kill a frame or hang one.
//
// recover() catches a panic. It does not catch a call that never returns, so
// the loop carries two bounds of its own: a count of the tokens the block may
// yield, and a wall clock on each step. The count is the guard that holds: a
// lexer that spins on empty tokens is caught within microseconds, whatever the
// clock says. The clock catches a lexer stuck inside one match.
func lexTints(lex chroma.Lexer, text string) (tints []Tint) {
	defer func() {
		if recover() != nil {
			tints = nil
		}
	}()
	it, err := lex.Tokenise(nil, text)
	if err != nil || it == nil {
		return nil
	}
	// The ceiling the block's own size justifies: a real lexer emits under one
	// token per byte, so eight per byte plus a slack of 64 leaves every real
	// fence far inside and bails a run that will not end.
	ceiling := tintTokensPerByte*len(text) + tintTokenSlack
	tints = make([]Tint, len(text))
	at, count := 0, 0
	for {
		step := time.Now()
		tok := it()
		count++
		if time.Since(step) > tintStepBudget || count > ceiling {
			return nil
		}
		if tok == chroma.EOF {
			break
		}
		end := at + len(tok.Value)
		if end > len(tints) {
			end = len(tints)
		}
		if t := tintOf(tok.Type); t != TintNone {
			for i := at; i < end; i++ {
				tints[i] = t
			}
		}
		at += len(tok.Value)
		if at >= len(tints) {
			break
		}
	}
	return tints
}

// tintOf maps one chroma token class onto the Tint set. chroma files a token
// under a category a thousand wide and a sub-category a hundred wide, so the
// coarse range is read first and the sub-category picks the literals, the names
// and a diff's own marks out of it. Anything unclassified is TintNone, which
// paints as plain code.
func tintOf(t chroma.TokenType) Tint {
	switch t {
	case chroma.KeywordConstant, chroma.NameConstant:
		return TintConstant
	case chroma.NameFunction, chroma.NameFunctionMagic:
		return TintFunction
	case chroma.NameOther:
		return TintVariable
	case chroma.GenericHeading, chroma.GenericSubheading:
		return TintHeading
	case chroma.GenericDeleted:
		return TintDeleted
	case chroma.GenericInserted:
		return TintInserted
	}
	switch t.Category() {
	case chroma.Keyword:
		if t == chroma.KeywordType {
			return TintType
		}
		return TintKeyword
	case chroma.Name:
		switch t.SubCategory() {
		case chroma.NameVariable, chroma.NameBuiltin:
			return TintVariable
		}
		return TintNone
	case chroma.Literal:
		switch t.SubCategory() {
		case chroma.LiteralString:
			return TintString
		case chroma.LiteralNumber:
			return TintNumber
		}
		return TintNone
	case chroma.Operator:
		return TintOperator
	case chroma.Punctuation:
		return TintPunctuation
	case chroma.Comment:
		return TintComment
	}
	return TintNone
}

// tintSpan cuts one line's Tint out of the block's. A tint set too short to
// hold the line is nil, so the line paints as plain code.
func tintSpan(all []Tint, at, n int) []Tint {
	if all == nil || at+n > len(all) {
		return nil
	}
	return all[at : at+n]
}

// paintTints is the Tint of every painted byte of a code line: from is the raw
// byte of the line each painted byte came from, so an expanded tab keeps the
// tint of the tab it grew out of and a dropped control byte leaves no hole.
func paintTints(tints []Tint, from []int) []Tint {
	if tints == nil {
		return nil
	}
	out := make([]Tint, len(from))
	for i, raw := range from {
		if raw >= 0 && raw < len(tints) {
			out[i] = tints[raw]
		}
	}
	return out
}
