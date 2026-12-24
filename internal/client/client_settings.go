package client

// The settings surface: a form the client builds for itself and answers itself.
// Nothing enters the daemon's form store and no form answer leaves the client.
// The form float paints it with the closed field vocabulary, so the screen is
// the same one a `dm form` puts up; only the submit differs, because the answer
// is a patch of config.kdl rather than a reply to whoever asked.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"dm/internal/configwrite"
	"dm/internal/keymap"
	"dm/internal/layout"
	"dm/internal/panel"
	"dm/internal/theme"
	"dm/internal/wire"
)

// settingsID is the form id the client gives itself. It never crosses the wire,
// so it is not a session id.
const settingsID = "settings"

// settingsBuiltinTheme is the theme option that deletes the theme node, because
// the built-in theme is what a config without the node runs.
const settingsBuiltinTheme = "built-in"

// The field order the surface declares, so a submit reads one index per
// setting. The fields sit in their sections: Display first, Behaviour second,
// Ask third.
const (
	settingsTheme = iota
	settingsGlyphs
	settingsShadow
	settingsPadding
	settingsTabMin
	settingsTabMax
	settingsLayout
	settingsPeek
	settingsPreview
	settingsWindowLabel
	settingsFold
	settingsHistory
	settingsPaletteRows
	settingsShelfLayout
	settingsShelfRail
	settingsShelfSize
	settingsAskRows
	settingsAskCols
	settingsAskSplit
)

// The three tabs the surface draws. A tab is a section of the same form, so the
// answer is still one flat object keyed by field name.
const (
	settingsDisplaySection   = "Display"
	settingsBehaviourSection = "Behaviour"
	settingsAskSection       = "Ask"
)

// The bounds the fields carry, restated from the parser because its constants
// are unexported. A bound the config does not have stays off the field: a capped
// field would open on the cap, not the value in force.
const (
	settingsPadFloor      = 0
	settingsPadCeiling    = 4
	settingsTabWidthFloor = 3
	settingsHistoryFloor  = 100
	settingsHistoryCeil   = 32768
	settingsPaletteFloor  = 1
	settingsPreviewFloor  = 0
	settingsPreviewCeil   = 100
	settingsShelfFloor    = 20
	settingsShelfCeil     = 100
	settingsAskRowsFloor  = 8
	settingsAskRowsCeil   = 64
	settingsAskColsFloor  = 40
	settingsAskColsCeil   = 240
	settingsAskSplitFloor = 20
	settingsAskSplitCeil  = 80
)

// openSettings puts the settings float on the focused pane. The client owns the
// document: it reads the running config for the opening values and answers the
// form itself, so no request is sent and no state is written to the daemon.
func (t *tui) openSettings() {
	if t.snap == nil {
		t.notify("no pane")
		return
	}
	if t.form != nil {
		t.notify("a form is open")
		return
	}
	cfg := t.km()
	reason := t.settingsSaveReason()
	v := &formView{
		id: settingsID, pane: t.snap.Focus, local: true,
		readOnly: t.readOnly, noSubmit: reason != "",
		form: wire.Form{
			ID: settingsID, Pane: t.snap.Focus, Title: "Settings", AskedBy: "dm",
			Fields: t.settingsFields(cfg),
		},
	}
	v.onSubmit = t.settingsSubmit
	v.reset(t.theme())
	// The reason paints on the float's status row, so the first screen says why
	// the save key is off instead of a tab the reader has not opened.
	v.note = reason
	// The values the form opened on, not the live ones: a submit compares
	// against these, so it writes only what the reader moved.
	v.opened = v.values()
	// The answer map drops a blank text row, so the raw row records the
	// template in force: a whitespace-only node stays a value, not a blank.
	v.opened["window-label"] = settingsTextRow(v, settingsWindowLabel)
	v.float = &panel.FloatingPane{ID: formFloatID, Active: true}
	v.float.Paint = func(b *bytes.Buffer, r layout.Rect) { v.paint(b, r, t.theme()) }
	t.form = v
	t.AddFloatingPane(v.float)
	t.mode = "form"
	t.armed = false
	t.inbuf = nil
	t.pending = false
	v.fit(t.snap, t.theme())
	t.dirty = true
}

// settingsSaveReason says why this client cannot write config.kdl, or empty
// when it can. A client that may only read, one that did not load the file and
// one with no path at all still open the surface: they show the truth and offer
// no submit.
func (t *tui) settingsSaveReason() string {
	switch {
	case t.keymapSeam:
		return "keymap given: no config to write"
	case t.readOnly:
		return "read-only: config cannot be written"
	}
	if _, err := keymap.DefaultPath(); err != nil {
		return "no config path: no file to write"
	}
	return ""
}

// settingsSubmit writes the changed nodes to config.kdl, reloads, and closes the
// float. A refusal or a write error keeps the float open with the message on it.
func (t *tui) settingsSubmit() {
	v := t.form
	if v == nil || !v.local {
		return
	}
	path, err := keymap.DefaultPath()
	if err != nil {
		t.settingsNote(err)
		return
	}
	src, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.settingsNote(err)
		return
	}
	text := string(src)
	if os.IsNotExist(err) {
		text = keymap.DefaultKDL()
	}
	changes := settingsChanges(v)
	if len(changes) == 0 {
		t.closeSettings()
		t.notify("settings saved")
		return
	}
	if err := t.settingsThemeError(changes); err != nil {
		t.settingsNote(err)
		return
	}
	if err := settingsRuleError(v, changes); err != nil {
		t.settingsNote(err)
		return
	}
	out, err := configwrite.Patch(text, changes)
	if err != nil {
		t.settingsNote(err)
		return
	}
	if _, err := keymap.ParseConfig(out); err != nil {
		t.settingsNote(err)
		return
	}
	if err := writeConfigFile(path, out); err != nil {
		t.settingsNote(err)
		return
	}
	t.closeSettings()
	// The write landed, so the save is reported. A reload the new file fails
	// raises its own toast after this one, so the failure is the newest row.
	t.notify("settings saved")
	if err := t.reload(); err != nil {
		t.configFailed()
	}
}

// settingsThemeError loads the theme a change names, so a save never installs a
// theme file the reload will refuse. The built-in theme is the absent node, so
// no file is read for it.
func (t *tui) settingsThemeError(changes []configwrite.Change) error {
	for _, ch := range changes {
		if ch.Node != "theme" || ch.Value == "" {
			continue
		}
		name, err := strconv.Unquote(ch.Value)
		if err != nil {
			return fmt.Errorf("theme %s: %w", ch.Value, err)
		}
		path, err := keymap.DefaultPath()
		if err != nil {
			return err
		}
		if _, err := theme.LoadThemeFile(filepath.Dir(path), name); err != nil {
			return err
		}
	}
	return nil
}

// settingsNote keeps the float open with the reason it could not save.
func (t *tui) settingsNote(err error) {
	v := t.form
	if v == nil {
		return
	}
	v.pending = false
	v.note = err.Error()
	if t.snap != nil {
		v.fit(t.snap, t.theme())
	}
	t.dirty = true
}

// closeSettings takes the float down and lets a daemon form that arrived behind
// it through.
func (t *tui) closeSettings() {
	if t.form == nil || !t.form.local {
		return
	}
	t.closeFormFloat()
	t.syncForm()
}

// writeConfigFile writes text beside path and renames it over path, so a reader
// sees the old file or the new one and never a half-written one. A symlinked
// config keeps its link: the write lands on the file the link names, so a
// dotfiles checkout stays the source the link points at.
func writeConfigFile(path, text string) error {
	target := path
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(path)
		if rerr != nil {
			return fmt.Errorf("write %s: %w", path, rerr)
		}
		target = resolved
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".config.kdl.")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(name, target); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
