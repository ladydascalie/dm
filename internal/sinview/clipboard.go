package sinview

// The two ways text and an image enter the line from outside the keyboard: the
// clipboard's image, and the editor. Both are ports of sin's clipboard.go and
// ui.go. The platform commands are seams, because a test has no Wayland display
// and no terminal to open an editor on.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// clipboardImage is one image the clipboard served: its bytes, and the
// extension that decides the data URL's type.
type clipboardImage struct {
	data []byte
	ext  string
}

// clipboardLookPath says whether a reader exists, and clipboardRun reads it.
// A test swaps both to answer without a clipboard.
var (
	clipboardLookPath = exec.LookPath
	clipboardRun      = func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).Output()
	}
)

// readClipboardImage returns the first image the clipboard serves: wl-paste on
// Wayland, then xclip on X11, png before jpeg because png is what a screenshot
// tool puts there. An error means no image, so the caller's answer is a notice.
func readClipboardImage() (clipboardImage, error) {
	for _, c := range []struct {
		cmd  string
		args []string
		ext  string
	}{
		{"wl-paste", []string{"--no-newline", "--type", "image/png"}, ".png"},
		{"wl-paste", []string{"--no-newline", "--type", "image/jpeg"}, ".jpg"},
		{"xclip", []string{"-selection", "clipboard", "-t", "image/png", "-o"}, ".png"},
	} {
		if _, err := clipboardLookPath(c.cmd); err != nil {
			continue
		}
		out, err := clipboardRun(c.cmd, c.args...)
		if err == nil && len(out) > 0 {
			return clipboardImage{data: out, ext: c.ext}, nil
		}
	}
	return clipboardImage{}, errors.New("no image on the clipboard")
}

// imageDir is where a pasted image lands: the temp root, so another pane can
// open or edit it without hunting. SIN_IMAGE_DIR moves the root.
func imageDir(session string) string {
	root := os.Getenv("SIN_IMAGE_DIR")
	if root == "" {
		root = filepath.Join(os.TempDir(), "sin-images")
	}
	return filepath.Join(root, session)
}

// saveClipboardImage keeps the bytes where the request reads them again and a
// human finds them later: the first free image-N in the session's directory.
// The extension is the data URL's type.
func saveClipboardImage(dir string, img clipboardImage) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		path := filepath.Join(dir, fmt.Sprintf("image-%d%s", n, img.ext))
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.WriteFile(path, img.data, 0o644); err != nil {
			return "", err
		}
		return path, nil
	}
}

// editorText is the editor's file as the prompt takes it: the line keeps its
// newlines, because the prompt block paints one row per line, and only the
// trailing newline every editor leaves behind is dropped. A CRLF file is
// rewritten with the newlines the line itself uses.
func editorText(s string) string {
	body := strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimRight(body, "\n")
}

// flattenLines folds a block of text onto one row: lines joined with a space.
// It is sin's flattenPaste, and it is what the queued strip paints, because a
// queued message is one row.
func flattenLines(s string) string {
	lines := strings.Split(editorText(s), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	return strings.Join(lines, " ")
}

// writePromptFile is the editor's subject: the line, in a temp .md, which the
// editor may leave as it found it or rewrite whole.
func writePromptFile(text string) (string, error) {
	f, err := os.CreateTemp("", "dm-prompt-*.md")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_, werr := f.WriteString(text)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(path)
		return "", werr
	}
	return path, nil
}

// editorArgs is $EDITOR, then $VISUAL, then vi, with the file last. Fields let
// flags travel; no editor here needs a quoted argument with a space.
func editorArgs(path string) []string {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = "vi"
	}
	fields := strings.Fields(editor)
	if len(fields) == 0 {
		fields = []string{"vi"}
	}
	return append(fields, path)
}
