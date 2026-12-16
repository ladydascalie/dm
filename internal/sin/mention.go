package sin

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The @path grammar lives here, once, and the view derives the same token from
// the caret when the operator types it.
//
// The rule: a token is a run of non-space runes; it is a mention when its first
// rune is '@' and at least one rune follows it, and it ends at the next space.
// So "me@host" is not a mention, because the '@' is not the token's first rune.
//
// A token ends at the next space, so a sentence's punctuation rides on it, and
// the token is what the path must be exactly: "see @a.go, then @b.go" leaves a
// comma on the first token, that token is not a path, and @a.go is not attached.
// The report names it, so the cost is a lost attachment and one line, never a
// silent drop. Punctuation is not trimmed from the token, because a file may
// legitimately end in one and the view's token reader must stay exactly this
// rule. So a mention that ends a clause should carry the punctuation after it,
// or be the last word: "see @a.go and @b.go" attaches both.
//
// The mention never leaves the line. The content the model reads is the text
// the operator typed, mention and all, and each file's content arrives beside
// it as its own part. So a token naming no file needs no special case in the
// content: it stays a plain word, and the turn's report says why nothing came
// with it.

// Mention is one @token from the operator's line: the word as typed, and the
// absolute path it names. Path is empty and Err says why when the token names
// no file this turn may attach.
type Mention struct {
	// Token is the word as typed, with its '@'.
	Token string
	// Path is the absolute path the token resolved to.
	Path string
	// Err is why the token resolves to nothing: it escapes the workspace, or it
	// is an absolute path outside the session's scratch directory.
	Err error
}

// mentionTokens returns every mention token in line, in order, as typed with
// its '@'. The grammar is the doc comment above; this is its one reader.
func mentionTokens(line string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(line, unicode.IsSpace) {
		rest, ok := strings.CutPrefix(word, "@")
		if !ok || rest == "" {
			continue
		}
		out = append(out, word)
	}
	return out
}

// mentionPaths is every mention in line, in order and without duplicates, each
// carrying the path resolve gave it or why it has none.
//
// resolve is the registry's own rule, not a second one: a mention is a path
// relative to the workspace, ".." does not escape it, and an absolute path is
// refused unless it is under the session's scratch directory.
//
// Two tokens that resolve to one path are one mention, so a file named twice is
// attached once. A token that resolves to nothing is deduplicated on its own
// text, so a repeated bad token earns one line in the report and no more.
func mentionPaths(line string, resolve func(string) (string, error)) []Mention {
	var out []Mention
	seenPath := map[string]bool{}
	seenToken := map[string]bool{}
	for _, token := range mentionTokens(line) {
		path, err := resolve(strings.TrimPrefix(token, "@"))
		if err != nil {
			if !seenToken[token] {
				seenToken[token] = true
				out = append(out, Mention{Token: token, Err: err})
			}
			continue
		}
		if seenPath[path] {
			continue
		}
		seenPath[path] = true
		out = append(out, Mention{Token: token, Path: path})
	}
	return out
}

// The attachment bound: 64 KB for one file and 256 KB for one turn, in bytes of
// file content. A turn is one message, so the turn bound is the message's
// bound. Files are taken in the order the operator named them; the first ones
// get their share and a later one may find the budget spent. Every cut and
// every skip leaves a line inside the part naming the real size, so a model is
// never handed a silent cut and never a path that vanished.
const (
	attachFileCap = 64 * 1024
	attachTurnCap = 256 * 1024
)

// attachShare is how much of one file a message may carry, decided from the
// file's size alone.
type attachShare struct {
	// Size is the file's real size on disk, or -1 when it could not be stat'd.
	Size int64
	// Bytes is the content allowance for this file.
	Bytes int
	// TurnBound reports that the turn's budget, not the file's own cap, is what
	// limited Bytes, so the truncation line can say which bound did the cutting.
	TurnBound bool
	// Spent reports that the budget was already gone, so this file carries a
	// skip line and no content.
	Spent bool
}

// attachShares spends the turn's budget over files in order. It is stat-only on
// purpose: both fileParts and attachChars call it, and both must agree about
// which file gets which bytes before either reads one.
//
// A file that turns out to be binary still spends its share, so a binary file
// does not hand the allowance it did not use to the next one.
func attachShares(files []string) []attachShare {
	out := make([]attachShare, len(files))
	left := attachTurnCap
	for i, path := range files {
		share := attachShare{Size: -1}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			share.Size = info.Size()
		}
		real := share.Size
		if real < 0 {
			real = 0
		}
		allow := int(min(real, attachFileCap))
		if left == 0 && real > 0 {
			share.Spent = true
			out[i] = share
			continue
		}
		share.TurnBound = allow > left
		share.Bytes = min(allow, left)
		out[i] = share
		left -= share.Bytes
	}
	return out
}

// attachChars is how many bytes the request will carry for one message's files:
// each part's path line, then its content or its skip line. It is the number
// requestChars adds to the conversation's share, so /timeline does not
// under-report a turn that carried 200 KB of source.
//
// It counts exactly what fileParts sends, because it walks the same files with
// the same bound, so the census and the wire cannot disagree. It is not
// stat-only: the sizes alone cannot tell a source file from a PNG, and a binary
// file carries one skip line rather than its share. The reads are the same reads
// the request makes and are bounded the same way.
func attachChars(files []string) int {
	total := 0
	for _, part := range fileParts(files) {
		total += len(part)
	}
	return total
}

// attachRead is one attached file as the wire found it.
type attachRead struct {
	// Content is the text the part carries: the file's head within the
	// allowance. Empty when Skip says why there is none.
	Content string
	// Carried is how many of the file's own bytes are in Content, so a report
	// counts the file and not the truncation line that came with it.
	Carried int
	// Full reports that Content is the whole file, which is what lets the turn
	// record the guard's hash from what it sent.
	Full bool
	// Skip is the one line the part carries in place of content: a binary file,
	// a spent budget, or a file that could not be read.
	Skip string
	// Reason is the short phrase the turn's report uses for the same fact.
	Reason string
}

// attachBudgetSpent is the skip line for a file the turn had no budget left
// for. It names the bound, so a model reads why the file arrived without
// content rather than reading an empty part.
func attachBudgetSpent(path string) string {
	return fmt.Sprintf("[attachment skipped: %s: the turn's %s attachment budget was spent]", path, size(attachTurnCap))
}

// attachText reads one file within its share. It never reads more than the
// share allows, so a 2 GB file costs one Stat and at most 64 KB of reading.
//
// The Stat comes before the Open on purpose: opening a FIFO blocks until a
// writer appears, and nothing here threads a context to cancel it with. A path
// that is not a regular file is refused by its mode, so a named pipe a tree
// happens to hold costs the turn nothing.
func attachText(path string, share attachShare) attachRead {
	if share.Spent {
		return attachRead{
			Skip:   attachBudgetSpent(path),
			Reason: "the turn's attachment budget was spent",
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		return unreadable(path, err)
	}
	if !info.Mode().IsRegular() {
		return unreadable(path, errors.New("not a regular file"))
	}

	f, err := os.Open(path)
	if err != nil {
		return unreadable(path, err)
	}
	defer func() { _ = f.Close() }()

	b, err := io.ReadAll(io.LimitReader(f, int64(share.Bytes)))
	if err != nil {
		return unreadable(path, err)
	}
	real := info.Size()
	if bytes.IndexByte(b, 0) >= 0 {
		// A NUL byte is the oldest and still the best test for a binary file: a
		// source file never holds one, and an ELF or PNG header holds one early.
		return attachRead{
			Skip:   "[binary file skipped: " + path + "]",
			Reason: "binary file skipped",
		}
	}
	if !utf8.Valid(b) {
		// A cut can land inside a rune, so trim back to a boundary before
		// calling a text file binary.
		b = trimToRune(b)
		if b == nil {
			return attachRead{
				Skip:   "[binary file skipped: " + path + "]",
				Reason: "binary file skipped",
			}
		}
	}
	out := attachRead{Content: string(b), Carried: len(b), Full: int64(len(b)) == real}
	if !out.Full {
		out.Content += "\n" + truncationLine(real, len(b), share.TurnBound)
	}
	return out
}

// unreadableLine is the one line a part carries for a path the message cannot
// get content from: a missing file, something the process may not read, or
// something that is not a regular file at all. The path is in it, so the model
// sees what was named and why it is not there.
func unreadableLine(path string) string {
	return "[unreadable file skipped: " + path + "]"
}

// unreadable is the skip result for those cases.
func unreadable(path string, err error) attachRead {
	return attachRead{
		Skip:   unreadableLine(path),
		Reason: err.Error(),
	}
}

// trimToRune drops up to a rune's worth of trailing bytes, so a slice cut mid
// rune is not mistaken for binary. A slice still invalid after that is binary,
// and comes back nil.
func trimToRune(b []byte) []byte {
	for range utf8.UTFMax - 1 {
		if utf8.Valid(b) {
			return b
		}
		if len(b) == 0 {
			return nil
		}
		b = b[:len(b)-1]
	}
	if utf8.Valid(b) {
		return b
	}
	return nil
}

// truncationLine is the line a cut part carries, naming the file's real size so
// the model knows what it was not shown. It also says which bound cut it: the
// file's own cap, or the turn's shared budget.
func truncationLine(real int64, carried int, turnBound bool) string {
	if turnBound {
		return fmt.Sprintf("... truncated: the file is %s, this part carries the first %s of the turn's %s attachment budget ...",
			size(int(real)), size(carried), size(attachTurnCap))
	}
	return fmt.Sprintf("... truncated: the file is %s, this part carries the first %s ...",
		size(int(real)), size(carried))
}

// attachment is what one turn's line carried: the paths the message names, and
// the one line the operator reads about them. Files is empty and Report is
// empty when the line named no mention at all.
type attachment struct {
	Files  []string
	Report string
}

// attach reads what the line names. A mention that resolves to a readable file
// is a path the message carries. A mention that does not is left in the content
// as a plain word and named in the report, so nothing is dropped in silence.
//
// The guard's hash comes from the content this turn sent, so a file the session
// already recorded through the read tool records the same bytes again and never
// a second read for the record's sake. A file the bound cut records no hash at
// all: the model was shown a head, and claiming the session read the whole file
// would let a later edit pass a check the model never satisfied.
func (a *Agent) attach(line string) attachment {
	mentions := mentionPaths(line, a.tools.resolve)
	if len(mentions) == 0 {
		return attachment{}
	}

	var notes []string
	cands := make([]Mention, 0, len(mentions))
	for _, m := range mentions {
		if m.Err != nil {
			notes = append(notes, m.Token+": "+m.Err.Error())
			continue
		}
		info, err := os.Stat(m.Path)
		switch {
		case err != nil:
			notes = append(notes, m.Token+": "+err.Error())
		case info.IsDir():
			notes = append(notes, m.Token+": is a directory")
		default:
			cands = append(cands, m)
		}
	}

	shares := attachShares(mentionPathsOf(cands))
	var (
		files     []string
		carried   int
		truncated int
	)
	for i, m := range cands {
		got := attachText(m.Path, shares[i])
		files = append(files, m.Path)
		if got.Skip != "" {
			notes = append(notes, m.Token+": "+got.Reason)
			continue
		}
		carried += got.Carried
		if got.Full {
			a.tools.recordFile(m.Path, []byte(got.Content))
			continue
		}
		truncated++
	}

	var parts []string
	if n := len(files); n > 0 {
		line := fmt.Sprintf("attached %s, %s", plural(n, "file"), size(carried))
		if truncated > 0 {
			line += fmt.Sprintf(" (%d truncated)", truncated)
		}
		parts = append(parts, line)
	}
	parts = append(parts, notes...)
	return attachment{Files: files, Report: strings.Join(parts, "; ")}
}

// mentionPathsOf is the resolved paths of a mention list, in order.
func mentionPathsOf(ms []Mention) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Path)
	}
	return out
}
