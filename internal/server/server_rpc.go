package server

import (
	"errors"
	"fmt"
	"log"
	"strings"

	"dm/internal/wire"
)

// errRecordLaneScreen answers a screen request from a client that asked for
// records: the lane it chose carries the pane's content as records, so no picture
// will ever be sent to it.
var errRecordLaneScreen = errors.New("this client is on the record lane: it draws from records, not from screens")

// reqHandlers routes each wire action to the method that runs it. A map keeps
// the router flat: one entry per action and no case body in the router.
var reqHandlers = map[string]func(*server, *client, wire.Msg){
	"ping":              (*server).reqPing,
	"term-colours":      (*server).reqTermColours,
	"stats":             (*server).reqStats,
	"list":              (*server).reqList,
	"ls":                (*server).reqList,
	"layout":            (*server).reqLayout,
	"web-info":          (*server).reqWebInfo,
	"web-restart":       (*server).reqWebRestart,
	"read":              (*server).reqRead,
	"screen":            (*server).reqScreen,
	"record-sub":        (*server).reqRecordSub,
	"history":           (*server).reqHistory,
	"float-open":        (*server).reqFloatOpen,
	"float-close":       (*server).reqFloatClose,
	"yank":              (*server).reqYank,
	"replay":            (*server).reqReplay,
	"status":            (*server).reqStatus,
	"write-to":          (*server).reqWriteTo,
	"exec":              (*server).reqWriteTo,
	"keys":              (*server).reqKeys,
	"synchronize-panes": (*server).reqSynchronizePanes,
	"scroll-layout":     (*server).reqScrollLayout,
	"toggle-secrets":    (*server).reqToggleSecrets,
	"split":             (*server).reqSplit,
	"zoom-pane":         (*server).reqZoomPane,
	"reload":            (*server).reqReload,
	"size":              (*server).reqSize,
	"restart":           (*server).reqRestart,
	"set-rail":          (*server).reqSetRail,
	"swap-panes":        (*server).reqSwapPanes,
	"move-pane":         (*server).reqMovePane,
	"resize-split":      (*server).reqResizeSplit,
	"select-layout":     (*server).reqSelectLayout,
	"focus":             (*server).reqFocus,
	"focus-dir":         (*server).reqFocusDir,
	"next-pane":         (*server).reqNextPane,
	"prev-pane":         (*server).reqNextPane,
	"close-pane":        (*server).reqClosePane,
	"shelve-pane":       (*server).reqShelvePane,
	"pop-pane":          (*server).reqPopPane,
	"close-window":      (*server).reqCloseWindow,
	"new-window":        (*server).reqNewWindow,
	"run-plugin":        (*server).reqRunPlugin,
	"plugin-list":       (*server).reqPluginList,
	"next-window":       (*server).reqNextWindow,
	"prev-window":       (*server).reqNextWindow,
	"select-window":     (*server).reqSelectWindow,
	"new-workspace":     (*server).reqNewWorkspace,
	"next-workspace":    (*server).reqNextWorkspace,
	"prev-workspace":    (*server).reqNextWorkspace,
	"list-workspaces":   (*server).reqListWorkspaces,
	"list-panes":        (*server).reqListPanes,
	"pane":              (*server).reqPane,
	"toggle-fold":       (*server).reqToggleFold,
	"set-pane-name":     (*server).reqSetPaneName,
	"focus-window":      (*server).reqFocusWindow,
	"focus-workspace":   (*server).reqFocusWorkspace,
	"close-workspace":   (*server).reqCloseWorkspace,
	"move-window":       (*server).reqMoveWindow,
	"move-workspace":    (*server).reqMoveWorkspace,
	"rename-window":     (*server).reqRenameWindow,
	"msg-post":          (*server).reqMsgPost,
	"msg-list":          (*server).reqMsgList,
	"msg-clear":         (*server).reqMsgClear,
	"msg-wait":          (*server).reqMsgWait,
	"msg-sub":           (*server).reqMsgSub,
	"msg-watchers":      (*server).reqMsgWatchers,
	"msg-schema":        (*server).reqMsgSchema,
	"set-project":       (*server).reqSetProject,
	"rename-workspace":  (*server).reqRenameWorkspace,
	"secret-register":   (*server).reqSecretRegister,
	"secret-list":       (*server).reqSecretList,
	"secret-revoke":     (*server).reqSecretRevoke,
	"secret-use":        (*server).reqSecretUse,
	"secret-hydrate":    (*server).reqSecretHydrate,
	"secret-type":       (*server).reqSecretType,
	"secret-cover":      (*server).reqSecretCover,
	"secret-sync":       (*server).reqSecretSync,
	"ask-open":          (*server).reqAskOpen,
	"ask-await":         (*server).reqAskAwait,
	"ask-answer":        (*server).reqAskAnswer,
	"ask-close":         (*server).reqAskClose,
	"ask-list":          (*server).reqAskList,
	"form-open":         (*server).reqFormOpen,
	"form-await":        (*server).reqFormAwait,
	"form-answer":       (*server).reqFormAnswer,
	"form-close":        (*server).reqFormClose,
	"form-list":         (*server).reqFormList,
}

func (s *server) handleReq(cl *client, m wire.Msg) {
	if h, ok := reqHandlers[m.Action]; ok {
		h(s, cl, m)
		return
	}
	s.reply(cl, m, nil, fmt.Errorf("unknown action %q", m.Action))
}

// normaliseTermColour reads the two forms a terminal answers OSC 10 and OSC 11
// with and returns the xterm form rgb:RRRR/GGGG/BBBB. Anything else is an
// error naming the value.
// normaliseTermColour reads the two forms a terminal answers OSC 10 and OSC 11
// with and returns the xterm form rgb:RRRR/GGGG/BBBB. Anything else is an
// error naming the value.
func normaliseTermColour(s string) (string, error) {
	if strings.HasPrefix(s, "#") {
		h := strings.ToLower(s[1:])
		if len(h) != 6 || !isHex(h) {
			return "", fmt.Errorf("colour %q is not #rrggbb", s)
		}
		return "rgb:" + h[0:2] + h[0:2] + "/" + h[2:4] + h[2:4] + "/" + h[4:6] + h[4:6], nil
	}
	if strings.HasPrefix(s, "rgb:") {
		parts := strings.Split(s[len("rgb:"):], "/")
		if len(parts) != 3 {
			return "", fmt.Errorf("colour %q is not rgb:RRRR/GGGG/BBBB", s)
		}
		for _, p := range parts {
			if len(p) != 4 || !isHex(p) {
				return "", fmt.Errorf("colour %q is not rgb:RRRR/GGGG/BBBB", s)
			}
		}
		return "rgb:" + strings.ToLower(strings.Join(parts, "/")), nil
	}
	return "", fmt.Errorf("colour %q is not a terminal colour", s)
}

// isHex reports whether s is one or more hex digits.
func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > 'f' || (c > '9' && c < 'A') || (c > 'F' && c < 'a') {
			return false
		}
	}
	return true
}

// reqPing answers the ping action.
func (s *server) reqPing(cl *client, m wire.Msg) {
	s.reply(cl, m, map[string]any{"session": s.st.Name}, nil)
}

// reqTermColours answers the term-colours action.
func (s *server) reqTermColours(cl *client, m wire.Msg) {
	// A client reports the pair its own terminal answered. Normalise both
	// before storing, so a bad value changes nothing. An empty half is
	// left as it was: the client may have got only one reply.
	fg, bg := m.FG, m.BG
	if fg != "" {
		v, err := normaliseTermColour(fg)
		if err != nil {
			s.reply(cl, m, nil, err)
			return
		}
		fg = v
	}
	if bg != "" {
		v, err := normaliseTermColour(bg)
		if err != nil {
			s.reply(cl, m, nil, err)
			return
		}
		bg = v
	}
	if fg == "" && bg == "" {
		s.reply(cl, m, nil, nil)
		return
	}
	s.mu.Lock()
	tc := s.termColours
	if tc == nil {
		tc = &termColours{}
		s.termColours = tc
	}
	if fg != "" {
		tc.fg = fg
	}
	if bg != "" {
		tc.bg = bg
	}
	fg, bg = tc.fg, tc.bg
	panes := make([]*paneConn, 0, len(s.panes))
	for _, pc := range s.panes {
		panes = append(panes, pc)
	}
	s.mu.Unlock()
	for _, pc := range panes {
		if err := pc.send(wire.Msg{Action: "term-colours", FG: fg, BG: bg}); err != nil {
			log.Printf("pane %s: term-colours: %v", pc.id, err)
		}
	}
	s.reply(cl, m, nil, nil)
}

// reqList answers the list / ls action.
func (s *server) reqList(cl *client, m wire.Msg) {
	s.mu.Lock()
	snap := s.snapshotLocked()
	tree := cloneTree(s.st.ActiveWindow().Root)
	s.mu.Unlock()
	s.reply(cl, m, map[string]any{"snapshot": snap, "tree": tree}, nil)
}

// reqLayout answers the layout action.
func (s *server) reqLayout(cl *client, m wire.Msg) {
	// The live shape as a layout document, for `dm layout save`. Pane ids
	// stay live: layoutdoc.BuildInto renumbers them when the file comes
	// back in.
	s.mu.Lock()
	doc := s.captureLayoutLocked()
	s.mu.Unlock()
	s.reply(cl, m, map[string]any{"layout": doc}, nil)
}

// reqWebInfo answers the web-info action.
func (s *server) reqWebInfo(cl *client, m wire.Msg) {
	// A read: where the daemon's own web listener stands. The client's
	// URL float paints it, and `dm web` stays out of the way when the
	// daemon already serves the page. Nothing here mutates.
	s.reply(cl, m, s.webInfo(), nil)
}

// reqWebRestart answers the web-restart action.
func (s *server) reqWebRestart(cl *client, m wire.Msg) {
	// The daemon owns the listener, so only the daemon can rebind it. The
	// request names the address and token; the old listener closes before
	// the new one binds, and the answer is the web-info shape so the caller
	// prints the new URL or the new failure.
	s.reply(cl, m, s.webRestart(m.WebAddr, m.WebToken), nil)
}

// reqReload answers the reload action.
func (s *server) reqReload(cl *client, m wire.Msg) {
	// The client asks the server to re-read the file it owns. On a failed
	// read nothing changes and the error rides back; on success the layout
	// is resynced and the reply carries the padding now in force.
	if err := s.reloadConfig(); err != nil {
		s.reply(cl, m, nil, err)
		return
	}
	s.resync()
	s.mu.Lock()
	pad := s.cfg.Padding()
	s.mu.Unlock()
	s.reply(cl, m, map[string]any{"pad": pad}, nil)
}

// reqSize answers the size action.
func (s *server) reqSize(cl *client, m wire.Msg) {
	// The session's size as state: print it, or set it while no sizing
	// client owns it. The body lives in server_size.go.
	s.handleSize(cl, m)
}

// reqRestart answers the restart action.
func (s *server) reqRestart(cl *client, m wire.Msg) {
	// The operator wants the binary on disk to own the session again: an
	// upgrade, or a wedged server. The reply leaves first, then the server
	// goes in order and every client reconnects to the one that follows.
	// The panes never move, so nothing on screen is lost.
	s.reply(cl, m, map[string]any{"session": s.st.Name}, nil)
	s.restartServer()
}

// reqSetRail answers the set-rail action.
func (s *server) reqSetRail(cl *client, m wire.Msg) {
	rail := s.setRail(m.Index)
	s.syncSizes()
	s.pushSnapshot()
	s.reply(cl, m, map[string]any{"rail": rail}, nil)
}
