package tui

import (
	"os"
	"strings"
)

// EditorArgs is the program an editor handoff runs: $EDITOR, then $VISUAL,
// then vi, with the path last. Fields let flags travel; no editor here needs a
// quoted argument with a space. One home for the ladder, because two views hand
// the terminal to an editor.
func EditorArgs(path string) []string {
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
