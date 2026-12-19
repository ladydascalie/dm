package sin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMentionTokensReadsTheGrammar pins the one grammar both readers follow: a
// token is a run of non-space runes, it is a mention when its first rune is '@'
// and something follows it, and the mention is left on the token as typed.
func TestMentionTokensReadsTheGrammar(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []string
	}{
		{"no mention", "read the file please", nil},
		{"one mention", "@internal/sin/tools.go", []string{"@internal/sin/tools.go"}},
		{"mid line", "look at @a.go and tell me", []string{"@a.go"}},
		{"several", "@a.go then @b.go", []string{"@a.go", "@b.go"}},
		{"duplicate stays twice here", "@a.go @a.go", []string{"@a.go", "@a.go"}},
		{"leading mention after a tab", "\t@a.go", []string{"@a.go"}},
		{"an email is not a mention", "me@host wrote to @a.go", []string{"@a.go"}},
		{"a trailing comma stays on the token", "@a.go, then", []string{"@a.go,"}},
		{"a bare at is not a mention", "what is @ anyway", nil},
		{"an escape is still a token here", "read @../etc/passwd", []string{"@../etc/passwd"}},
		{"a newline separates tokens", "@a.go\n@b.go", []string{"@a.go", "@b.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mentionTokens(tc.line)
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("mentionTokens(%q) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

// mentionRegistry is the registry a mention resolves against: the workspace's
// own rule, and no scratch directory, so no absolute path is under it.
func mentionRegistry(t *testing.T) (*registry, string) {
	t.Helper()
	root := t.TempDir()
	return newRegistry(toolsConfig{root: root, sh: LocalRunner{Root: root}, session: "test"}), root
}

// TestMentionPathsResolveOneRule proves resolution is the registry's rule and
// not a second one: relative to the workspace, no ".." escape, no absolute path
// outside scratch, and one mention per resolved path.
func TestMentionPathsResolveOneRule(t *testing.T) {
	r, root := mentionRegistry(t)

	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := mentionPaths("see @a.go and @a.go and @../etc/passwd and @/etc/passwd", r.resolve)
	if len(got) != 3 {
		t.Fatalf("mentions = %+v, want one good path and two refusals", got)
	}
	if got[0].Path != filepath.Join(root, "a.go") || got[0].Err != nil {
		t.Fatalf("first mention = %+v, want the resolved workspace path", got[0])
	}
	if got[1].Err == nil || !strings.Contains(got[1].Err.Error(), "escapes the workspace") {
		t.Fatalf("a .. mention resolved: %+v", got[1])
	}
	if got[2].Err == nil || !strings.Contains(got[2].Err.Error(), "relative to the workspace") {
		t.Fatalf("an absolute mention resolved: %+v", got[2])
	}

	// A line naming only the same file twice is one mention.
	once := mentionPaths("@a.go @a.go", r.resolve)
	if len(once) != 1 {
		t.Fatalf("mentions = %+v, want the duplicate dropped", once)
	}
}

// TestMentionPathsAcceptsScratch proves the one absolute path that is allowed is
// the one the registry's resolve allows: a file under the session's scratch
// directory.
func TestMentionPathsAcceptsScratch(t *testing.T) {
	state := t.TempDir()
	log, err := OpenSession(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	r := newRegistry(toolsConfig{root: t.TempDir(), session: "s", stateDir: state})
	if r.scratch == "" {
		t.Fatal("the registry built no scratch directory")
	}
	probe := filepath.Join(r.scratch, "probe.txt")
	if err := os.WriteFile(probe, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := mentionPaths("@"+probe, r.resolve)
	if len(got) != 1 || got[0].Err != nil {
		t.Fatalf("mentions = %+v, want the scratch path accepted", got)
	}
	if got[0].Path != probe {
		t.Fatalf("path = %q, want %q", got[0].Path, probe)
	}
}

// contentParts decodes a wire message's content parts, and fails when the
// content is the plain string instead.
func contentParts(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, err := json.Marshal(m["content"])
	if err != nil {
		t.Fatal(err)
	}
	var parts []map[string]any
	if err := json.Unmarshal(raw, &parts); err != nil {
		t.Fatalf("content is not parts: %s", raw)
	}
	return parts
}

// partText is one part's text, or "" when it is not a text part.
func partText(p map[string]any) string {
	if p["type"] != "text" {
		return ""
	}
	s, _ := p["text"].(string)
	return s
}

// TestWireMessageFilesBecomeParts pins the part shape for the three shapes a
// message takes: files alone, files with images, and neither.
func TestWireMessageFilesBecomeParts(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.go")
	if err := os.WriteFile(src, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}

	// Files alone, with no content: parts, and the first part is the file.
	files := contentParts(t, wireMessage(Message{Role: "user", Files: []string{src}}))
	if len(files) != 1 {
		t.Fatalf("parts = %+v, want one file part", files)
	}
	want := src + "\npackage a\n"
	if got := partText(files[0]); got != want {
		t.Fatalf("part = %q, want %q", got, want)
	}

	// Files with images: the text line, the file, then the image.
	both := contentParts(t, wireMessage(Message{Role: "user", Content: "what is this", Files: []string{src}, Images: []string{img}}))
	if len(both) != 3 {
		t.Fatalf("parts = %+v, want text, file and image", both)
	}
	if both[0]["type"] != "text" || both[1]["type"] != "text" || both[2]["type"] != "image_url" {
		t.Fatalf("part order = %+v, want text, text, image_url", both)
	}
	if !strings.HasSuffix(partText(both[1]), "package a\n") {
		t.Fatalf("file part = %q", partText(both[1]))
	}

	// Neither: the plain string, exactly as before.
	plain := wireMessage(Message{Role: "assistant", Content: "hi"})
	if plain["content"] != "hi" {
		t.Fatalf("a message with no attachment stopped being a string: %v", plain["content"])
	}

	// A file that is not there is named, never dropped.
	gone := contentParts(t, wireMessage(Message{Role: "user", Files: []string{filepath.Join(dir, "gone.go")}}))
	if len(gone) != 1 || !strings.Contains(partText(gone[0]), "unreadable file skipped") {
		t.Fatalf("parts = %+v, want a skip line naming the path", gone)
	}
}

// TestWireMessageCutsPerFile proves the per-file bound cuts one file and says so
// inside the part, naming the file's real size.
func TestWireMessageCutsPerFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "big.go")
	body := strings.Repeat("x", attachFileCap*3)
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	parts := contentParts(t, wireMessage(Message{Role: "user", Files: []string{src}}))
	if len(parts) != 1 {
		t.Fatalf("parts = %+v, want one part", parts)
	}
	text := partText(parts[0])
	if len(text) >= len(body) {
		t.Fatalf("the part carried the whole file: %d bytes", len(text))
	}
	if !strings.Contains(text, "... truncated: the file is ") {
		t.Fatalf("the cut carried no truncation line: %q", text[max(0, len(text)-200):])
	}
	if !strings.Contains(text, size(len(body))) {
		t.Fatalf("the truncation line does not name the real size %s", size(len(body)))
	}
	if strings.Contains(text, "attachment budget") {
		t.Fatalf("a per-file cut named the turn's budget: %q", text[max(0, len(text)-200):])
	}
}

// TestWireMessageCutsPerTurn proves the turn's budget is its own bound, with its
// own truncation line, and that a file past it keeps its path and a skip line.
func TestWireMessageCutsPerTurn(t *testing.T) {
	dir := t.TempDir()
	var files []string
	// Four files of 60 KB spend 240 KB of the 256 KB budget, so the fifth finds
	// 16 KB left and a sixth finds nothing.
	for i := range 4 {
		path := filepath.Join(dir, fmt.Sprintf("small%d.go", i))
		if err := os.WriteFile(path, []byte(strings.Repeat("y", 60*1024)), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	fifth := filepath.Join(dir, "fifth.go")
	if err := os.WriteFile(fifth, []byte(strings.Repeat("z", 200*1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	files = append(files, fifth)
	sixth := filepath.Join(dir, "sixth.go")
	if err := os.WriteFile(sixth, []byte("package sixth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files = append(files, sixth)

	parts := contentParts(t, wireMessage(Message{Role: "user", Files: files}))
	if len(parts) != len(files) {
		t.Fatalf("parts = %d, want one per file: %d", len(parts), len(files))
	}
	cut := partText(parts[4])
	if !strings.Contains(cut, "attachment budget") {
		t.Fatalf("the fifth file did not name the turn's budget: %q", cut[max(0, len(cut)-240):])
	}
	if !strings.Contains(cut, size(200*1024)) {
		t.Fatalf("the turn-bound cut does not name the real size %s", size(200*1024))
	}
	spent := partText(parts[5])
	if !strings.Contains(spent, "attachment skipped") || !strings.Contains(spent, sixth) {
		t.Fatalf("the sixth file was dropped instead of skipped: %q", spent)
	}

	// The budget is the wire's, so the whole message stays near the turn cap.
	total := 0
	for _, p := range parts {
		total += len(partText(p))
	}
	if total > attachTurnCap+8*1024 {
		t.Fatalf("the message carried %d bytes, want about the %d byte turn cap", total, attachTurnCap)
	}
}

// TestWireMessageSkipsABinaryFile proves a file that is not valid UTF-8 becomes
// one skip line naming the path, never a dropped path.
func TestWireMessageSkipsABinaryFile(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0x00, 0xff, 0xfe, 0x01, 0x80}, 0o644); err != nil {
		t.Fatal(err)
	}

	parts := contentParts(t, wireMessage(Message{Role: "user", Files: []string{bin}}))
	if len(parts) != 1 {
		t.Fatalf("parts = %+v, want one part", parts)
	}
	text := partText(parts[0])
	if text != bin+"\n[binary file skipped: "+bin+"]" {
		t.Fatalf("part = %q, want the skip line", text)
	}
}

// attachAgent is the loop wired to a stub provider, with the stub and the
// workspace handed back so a test can read the request and put a file in it.
func attachAgent(t *testing.T, answer string) (*Agent, string, *stubTransport) {
	t.Helper()
	root := t.TempDir()
	log, err := OpenSession(t.TempDir(), "attach")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	prompts := Prompts{System: "test system prompt", Fold: "test fold prompt"}
	cfg := Config{Key: "k", Model: "test/model", Workspace: root}
	a := NewAgent(cfg, log, Options{Prompts: &prompts, Env: func(string) string { return "" }, MCP: testMCP()})
	srv := newStubTransport(t, answer)
	a.client.HTTP = srv.client()
	a.client.Router = nil
	return a, root, srv
}

// TestTurnTypedAttachesAFile proves the whole path: the mention resolves, the
// turn carries the file, the log keeps the path and never the bytes, and the
// typed line reaches the log unchanged.
func TestTurnTypedAttachesAFile(t *testing.T) {
	a, root, srv := attachAgent(t, streamText("ok", 5, 2))

	src := filepath.Join(root, "a.go")
	if err := os.WriteFile(src, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }
	if err := a.Turn(context.Background(), "explain @a.go"); err != nil {
		t.Fatal(err)
	}

	// The log carries the path and the typed line, and never the content.
	var user *Message
	for _, r := range a.log.Transcript() {
		if r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user" {
			user = r.Msg
			if r.Input != "" {
				t.Fatalf("the typed line was rewritten in the log: %q", r.Input)
			}
		}
	}
	if user == nil {
		t.Fatal("the turn wrote no user message")
	}
	if user.Content != "explain @a.go" {
		t.Fatalf("content = %q, want the typed line with its mention", user.Content)
	}
	if len(user.Files) != 1 || user.Files[0] != src {
		t.Fatalf("Files = %v, want the resolved path", user.Files)
	}
	for _, r := range a.log.Transcript() {
		if r.Msg != nil && strings.Contains(r.Msg.Content, "package a") {
			t.Fatalf("the log kept the file's bytes: %q", r.Msg.Content)
		}
	}

	// The report line says how many and how big, on the Steps channel.
	var reported string
	for _, s := range steps {
		if s.Kind == "attach" {
			reported = s.Text
		}
	}
	if !strings.Contains(reported, "attached 1 file") {
		t.Fatalf("report = %q, want the count and the size", reported)
	}

	// The wire carried the content as a part of its own.
	_, raw := srv.sent(t, 0)
	if !strings.Contains(raw, "package a") {
		t.Fatalf("the request did not carry the file: %s", raw)
	}
	if !strings.Contains(raw, `"type":"text"`) {
		t.Fatalf("the request carried no content part: %s", raw)
	}

	// The guard's hash came from the attached content, so an edit right after
	// the attach is not refused as "changed since the session read it": the
	// record says exactly what this turn sent.
	args, _ := json.Marshal(map[string]string{"path": "a.go", "old": "package a", "new": "package a // edited"})
	if got := a.tools.run(context.Background(), "edit", string(args)); strings.HasPrefix(got, "error:") {
		t.Fatalf("the edit after an attach was refused: %s", got)
	}
}

// TestTurnWithAMentionAndNoTextRuns proves an attachment is content enough to
// start a turn, the same way an image-only turn already is.
func TestTurnWithAMentionAndNoTextRuns(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	src := filepath.Join(root, "a.go")
	if err := os.WriteFile(src, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := a.TurnTyped(context.Background(), "", "@a.go", nil); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, r := range a.log.Transcript() {
		if r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user" {
			found = true
			if len(r.Msg.Files) != 1 {
				t.Fatalf("Files = %v, want the attachment", r.Msg.Files)
			}
		}
	}
	if !found {
		t.Fatal("a turn with a mention and no text wrote no message")
	}
}

// TestTurnReportsAMentionItCouldNotRead proves a mention that resolves to
// nothing stays a plain word and earns a line in the report.
func TestTurnReportsAMentionItCouldNotRead(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	if err := os.Mkdir(filepath.Join(root, "somedir"), 0o755); err != nil {
		t.Fatal(err)
	}

	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }
	if err := a.Turn(context.Background(), "look at @somedir and @gone.go and @../outside"); err != nil {
		t.Fatal(err)
	}

	var reported string
	for _, s := range steps {
		if s.Kind == "attach" {
			reported = s.Text
		}
	}
	for _, want := range []string{"@somedir: is a directory", "@gone.go:", "@../outside: ", "escapes the workspace"} {
		if !strings.Contains(reported, want) {
			t.Fatalf("report = %q, want %q", reported, want)
		}
	}

	for _, r := range a.log.Transcript() {
		if r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user" {
			if len(r.Msg.Files) != 0 {
				t.Fatalf("Files = %v, want nothing attached", r.Msg.Files)
			}
			if r.Msg.Content != "look at @somedir and @gone.go and @../outside" {
				t.Fatalf("the unreadable mentions left the content: %q", r.Msg.Content)
			}
		}
	}
}

// TestRequestCharsCountsAttachments proves the census counts what the wire will
// carry, so /timeline does not under-report a turn that carried source.
func TestRequestCharsCountsAttachments(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.go")
	body := strings.Repeat("z", 40*1024)
	if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	plain := requestChars([]Message{{Role: "user", Content: "explain @a.go"}}, nil, 0)
	attached := requestChars([]Message{{Role: "user", Content: "explain @a.go", Files: []string{src}}}, nil, 0)
	if attached.Msgs < plain.Msgs+len(body) {
		t.Fatalf("attached = %d, plain = %d, want at least the file's %d bytes counted", attached.Msgs, plain.Msgs, len(body))
	}
}

// TestAttachRecordsNoHashForACutFile proves the guard is not fooled: a file the
// bound cut was never shown in full, so no hash is recorded and a later edit is
// not refused against a head the model never read.
func TestAttachRecordsNoHashForACutFile(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	src := filepath.Join(root, "big.go")
	if err := os.WriteFile(src, []byte(strings.Repeat("x", attachFileCap*2)), 0o644); err != nil {
		t.Fatal(err)
	}

	att := a.attach("@big.go")
	if len(att.Files) != 1 {
		t.Fatalf("files = %v, want the path attached", att.Files)
	}
	if _, ok := a.log.FileHash(src); ok {
		t.Fatal("a cut file recorded a hash, so a later edit would be refused")
	}

	small := filepath.Join(root, "small.go")
	if err := os.WriteFile(small, []byte("package small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.attach("@small.go")
	if _, ok := a.log.FileHash(small); !ok {
		t.Fatal("a whole file recorded no hash, so the guard cannot fire")
	}
}

// TestAttachLineIsEmptyWithoutAMention proves a turn that named no file reports
// nothing at all.
func TestAttachLineIsEmptyWithoutAMention(t *testing.T) {
	a, _, _ := attachAgent(t, streamText("ok", 5, 2))
	if att := a.attach("just a question"); att.Report != "" || len(att.Files) != 0 {
		t.Fatalf("attach = %+v, want nothing", att)
	}
}

// TestMentionWithTrailingCommaCostsTheAttachment pins the cost the doc comment
// states: punctuation is not trimmed from the token, so a mention that ends a
// clause is not a path, earns a report line naming it, and attaches nothing. The
// token behaviour is deliberate, so this test is the record of its price.
func TestMentionWithTrailingCommaCostsTheAttachment(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	att := a.attach("see @a.go, then")
	if len(att.Files) != 0 {
		t.Fatalf("files = %v, want nothing: the comma is part of the token", att.Files)
	}
	if !strings.Contains(att.Report, "@a.go,") {
		t.Fatalf("report = %q, want the token named so the operator can see the cost", att.Report)
	}

	// The same line without the comma attaches.
	if got := a.attach("see @a.go then"); len(got.Files) != 1 {
		t.Fatalf("files = %v, want the file attached without the comma", got.Files)
	}
}

// TestAttachDoesNotBlockOnAFifo proves a named pipe costs the turn nothing: the
// Stat comes before the Open, so attach returns instead of waiting for a writer
// that may never appear. A FIFO lists in a tree, so the picker can offer one.
func TestAttachDoesNotBlockOnAFifo(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	pipe := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("this platform has no FIFO: %v", err)
	}

	done := make(chan attachment, 1)
	go func() { done <- a.attach("@pipe") }()
	select {
	case att := <-done:
		// The path stays in the message with a skip line, which is the
		// never-drop-a-path rule, and the report says why it carried nothing.
		if len(att.Files) != 1 {
			t.Fatalf("files = %v, want the pipe named and skipped", att.Files)
		}
		if !strings.Contains(att.Report, "not a regular file") {
			t.Fatalf("report = %q, want the mode named", att.Report)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("attach blocked on a FIFO: the turn would hang with no way to cancel it")
	}
}

// TestDeliveredLineCarriesItsMention proves a steered line obeys the same
// grammar as a sent one: an operator who types "also read @a.go" mid-turn hands
// the model the file and earns the report line, rather than a plain word.
func TestDeliveredLineCarriesItsMention(t *testing.T) {
	a, root, _ := attachAgent(t, streamText("ok", 5, 2))
	src := filepath.Join(root, "a.go")
	if err := os.WriteFile(src, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.Steer("also read @a.go")
	var steps []Turn
	a.Steps = func(s Turn) { steps = append(steps, s) }
	if _, err := a.deliver(queueSteer); err != nil {
		t.Fatal(err)
	}

	var user *Message
	for _, r := range a.log.Transcript() {
		if r.Kind == "msg" && r.Msg != nil && r.Msg.Role == "user" {
			user = r.Msg
		}
	}
	if user == nil {
		t.Fatal("the steered line wrote no message")
	}
	if len(user.Files) != 1 || user.Files[0] != src {
		t.Fatalf("Files = %v, want the mention attached on the steered line", user.Files)
	}
	if user.Content != "also read @a.go" {
		t.Fatalf("content = %q, want the operator's own wording", user.Content)
	}
	var reported string
	for _, s := range steps {
		if s.Kind == "attach" {
			reported = s.Text
		}
	}
	if !strings.Contains(reported, "attached 1 file") {
		t.Fatalf("report = %q, want the steered line's attachment reported", reported)
	}
}

// TestAttachCharsMatchesTheWire proves the census and the request cannot
// disagree: attachChars counts exactly the parts fileParts builds, over a whole
// file, a cut file, a binary file and a missing one.
func TestAttachCharsMatchesTheWire(t *testing.T) {
	dir := t.TempDir()
	whole := filepath.Join(dir, "whole.go")
	if err := os.WriteFile(whole, []byte("package whole\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(dir, "cut.go")
	if err := os.WriteFile(cut, []byte(strings.Repeat("x", attachFileCap*2)), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0x00, 0xff, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	files := []string{whole, cut, bin, filepath.Join(dir, "gone.go")}

	wire := 0
	for _, part := range fileParts(files) {
		wire += len(part)
	}
	if got := attachChars(files); got != wire {
		t.Fatalf("census = %d, wire = %d: the timeline would misreport the turn", got, wire)
	}
}
