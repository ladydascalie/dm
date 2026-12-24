package client

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"dm/internal/box"
	"dm/internal/wire"
)

// runAction runs one action from the main keymap.
func (t *tui) runAction(name string) {
	// One action per key, reported before it runs, so a harness sees the same
	// order the session does.
	t.emit(Event{Type: "action", Name: name})
	if t.runPaneAction(name) || t.runWindowAction(name) || t.runClientAction(name) {
		return
	}
	t.runUnboundAction(name)
}

// runPaneAction runs the actions that act on a pane. It reports whether it ran
// the name.
func (t *tui) runPaneAction(name string) bool {
	switch name {
	case "split-right":
		t.action("split", func(m *wire.Msg) { m.Dir = "right" })
	case "split-down", "split-down-alt":
		t.action("split", func(m *wire.Msg) { m.Dir = "down" })
	case "split-left":
		t.action("split", func(m *wire.Msg) { m.Dir = "left" })
	case "split-up":
		t.action("split", func(m *wire.Msg) { m.Dir = "up" })
	case "scrollback":
		t.startScrollOnFocus()
	case "copy-output":
		t.copyOutput()
	case "copy-screen":
		t.copyScreen()
	case "copy-pane-id":
		t.copyPaneID()
	case "focus-left", "focus-left-arrow":
		t.action("focus-dir", func(m *wire.Msg) { m.Dir = "left" })
	case "focus-down", "focus-down-arrow":
		t.action("focus-dir", func(m *wire.Msg) { m.Dir = "down" })
	case "focus-up", "focus-up-arrow":
		t.action("focus-dir", func(m *wire.Msg) { m.Dir = "up" })
	case "focus-right", "focus-right-arrow":
		t.action("focus-dir", func(m *wire.Msg) { m.Dir = "right" })
	case "next-pane":
		t.action("next-pane", nil)
	case "prev-pane":
		t.action("prev-pane", nil)
	case "close-pane":
		t.action("close-pane", nil)
	case "shelve-pane":
		// The focused pane leaves the layout and joins the shelf. Its shell
		// keeps running, and the reply's toast is the server's refusal, if any.
		t.action("shelve-pane", nil)
	case "toggle-shelf":
		t.shelfToggle()
	case "pop-pane":
		// While the shelf is up, G pops the member it shows; otherwise the pop
		// names no target and the server takes the shelf's active member.
		if t.shelf != nil {
			t.popShelf()
			break
		}
		t.actionOn("", "pop-pane", nil)
	default:
		return false
	}
	return true
}

// runWindowAction runs the actions that act on a window or a layout. It reports
// whether it ran the name.
func (t *tui) runWindowAction(name string) bool {
	switch name {
	case "close-window":
		pane := ""
		if t.snap != nil {
			pane = t.snap.Focus
		}
		wid := t.windowForPane(pane)
		if wid == "" {
			t.notify("no window for " + pane)
			t.disarm()
			return true
		}
		t.actionOn(wid, "close-window", nil)
	case "zoom-pane":
		t.action("zoom-pane", nil)
	case "new-window":
		t.action("new-window", nil)
	case "next-window":
		t.action("next-window", nil)
	case "prev-window":
		t.action("prev-window", nil)
	case "swap-next":
		t.action("swap-panes", func(m *wire.Msg) { m.Dir = "right" })
	case "swap-prev":
		t.action("swap-panes", func(m *wire.Msg) { m.Dir = "left" })
	case "next-layout":
		t.action("select-layout", func(m *wire.Msg) { m.Layout = "next" })
	case "layout-picker":
		openLayoutSwitcher(t)
	case "synchronize-panes":
		t.action("synchronize-panes", nil)
	case "scroll-layout":
		// Toggle scroll mode on the active window. The session holds the flag,
		// so the client caches nothing and the reply's snapshot carries it.
		t.action("scroll-layout", nil)
	case "toggle-secrets":
		p := t.focusedPane()
		if p == nil {
			t.notify("no pane")
			t.disarm()
			return true
		}
		t.toggleID++
		_ = t.conn.Send(wire.Msg{Type: "req", Action: "toggle-secrets", Target: p.ID, ID: t.toggleID})
		t.disarm()
	default:
		return false
	}
	return true
}

// runClientAction runs the actions that open a client overlay or change the
// client's own state. It reports whether it ran the name.
func (t *tui) runClientAction(name string) bool {
	switch name {
	case "new-workspace":
		t.action("new-workspace", nil)
	case "next-workspace":
		t.action("next-workspace", nil)
	case "switcher":
		openSwitcher(t)
	case "command-palette":
		openCommandPalette(t)
	case "pet":
		openPet(t)
	case "picker":
		t.openPicker()
	case "rename-workspace":
		t.openRenamePrompt()
	case "set-project":
		t.openProjectPrompt()
	case "toggle-rail":
		t.toggleRail()
	case "pan-left":
		t.panColumn(-1)
	case "pan-right":
		t.panColumn(1)
	case "web-url":
		// One temporary float with the link the daemon serves and its QR. The
		// same key closes it, which is why the action toggles here.
		t.openWebFloat()
	case "message-box":
		openBoxView(t, "")
	case "notification-centre":
		// The same float, opened on the notify branch. The action name stays,
		// so the N key and existing configs keep working.
		openBoxView(t, box.NotifyPrefix)
	case "toggle-ask":
		// Puts the question float away so the pane takes the keys again, then
		// brings it back with the picks it kept.
		t.toggleAsk()
	case "help":
		openKeymapView(t)
		t.disarm()
	case "detach", "detach-alt":
		t.quit = true
	case "dismiss", "dismiss-esc":
		t.disarm()
	case "send-prefix":
		if p := t.km().PrefixBytes(); len(p) > 0 && t.conn != nil {
			_ = t.conn.Send(wire.Msg{Type: "keys", Keys: append([]byte(nil), p...)})
		}
		t.disarm()
	case "reload":
		if err := t.reload(); err != nil {
			t.configFailed()
		}
		t.disarm()
	case "settings":
		// The float reads the running config and writes config.kdl itself, so
		// nothing goes to the daemon but the reload that follows a save.
		t.openSettings()
		t.disarm()
	case "restart-server":
		// The server answers by asking every client back, this one included:
		// the attach ends on the close frame and Run reconnects, or re-execs
		// the binary on disk first.
		if t.conn != nil {
			_ = t.conn.Send(wire.Msg{Type: "req", Action: "restart"})
		}
		t.disarm()
	default:
		return false
	}
	return true
}

// runUnboundAction runs a name no fixed action carries: a configured plugin, a
// configured command, or a numbered window key.
func (t *tui) runUnboundAction(name string) {
	if strings.HasPrefix(name, "plugin:") {
		t.runPlugin(strings.TrimPrefix(name, "plugin:"))
		return
	}
	if strings.HasPrefix(name, "command:") {
		t.runCommand(strings.TrimPrefix(name, "command:"))
		return
	}
	if strings.HasPrefix(name, "window-") {
		if n, err := strconv.Atoi(strings.TrimPrefix(name, "window-")); err == nil &&
			n >= 1 && n <= 10 {
			i := n - 1
			t.action("select-window", func(m *wire.Msg) { m.Index = i })
			return
		}
	}
	t.notify(fmt.Sprintf("no binding for %q", name))
	t.disarm()
}

// runPlugin asks the server to open a plugin pane beside the focused pane.
// The server resolves the declaration and the argv; the client only names the
// plugin and lets action set the target.
func (t *tui) runPlugin(name string) {
	if t.conn == nil || t.snap == nil {
		t.disarm()
		return
	}
	res, _ := json.Marshal(map[string]string{"name": name, "source": "key"})
	t.action("run-plugin", func(m *wire.Msg) {
		m.Res = res
	})
}

// runCommand opens a user command in a floating pane on the focused pane's
// folder, with the command's name as the panel label. The server resolves the
// folder and runs the text. A name the config does not define toasts and opens
// nothing.
func (t *tui) runCommand(name string) {
	run := ""
	for _, c := range t.km().Commands() {
		if c.Name == name {
			run = c.Run
			break
		}
	}
	if run == "" {
		t.notify("no command " + name)
		t.disarm()
		return
	}
	if t.conn == nil || t.snap == nil {
		t.disarm()
		return
	}
	t.openFloatFor(t.snap.Focus, run, name)
}

// arm shows the action box. It stays up until an action runs or esc
// dismisses it; it never expires on a timer.
func (t *tui) arm() {
	t.armed = true
	// A prefix that arrived in pieces waited with pending set. The arm starts a
	// fresh sequence, so that wait is over.
	t.pending = false
	t.toasts = nil
	t.dirty = true
}

func (t *tui) disarm() {
	t.armed = false
	t.dirty = true
}

func (t *tui) action(name string, fill func(*wire.Msg)) {
	target := ""
	if t.snap != nil {
		target = t.snap.Focus
	}
	t.actionOn(target, name, fill)
}

func (t *tui) actionOn(target, name string, fill func(*wire.Msg)) {
	m := wire.Msg{Type: "req", Action: name, Target: target}
	if fill != nil {
		fill(&m)
	}
	_ = t.conn.Send(m)
	t.disarm()
}
