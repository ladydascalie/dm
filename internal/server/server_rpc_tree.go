package server

import (
	"fmt"

	"dm/internal/layout"
	"dm/internal/wire"
)

// reqSplit answers the split action.
func (s *server) reqSplit(cl *client, m wire.Msg) {
	var id string
	err := s.mutation(func() error {
		var e error
		id, e = s.split(splitSpec{
			target: m.Target, dir: m.Dir, cwd: m.Cwd, name: m.Name,
			group: m.Group, owner: m.Owner,
			ratio: m.Ratio, noFocus: m.NoFocus, shelf: m.Shelf, argv: m.Argv,
		})
		return e
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"pane": id}, err)
}

// reqZoomPane answers the zoom-pane action.
func (s *server) reqZoomPane(cl *client, m wire.Msg) {
	// The target is the focus of the active window. One pane already fills
	// the area, so the action is a no-op there.
	s.mu.Lock()
	win := s.st.ActiveWindow()
	if len(layout.AllPanes(win.Root)) < 2 {
		s.mu.Unlock()
		s.reply(cl, m, map[string]any{"zoom": ""}, nil)
		return
	}
	if s.zoom == win.Focus {
		s.zoom = ""
	} else {
		s.zoom = win.Focus
	}
	zoom := s.zoom
	s.mu.Unlock()
	// resync, not afterMutation: afterMutation would clear the zoom it is
	// being asked to apply.
	s.resync()
	s.reply(cl, m, map[string]any{"zoom": zoom}, nil)
}

// reqSwapPanes answers the swap-panes action.
func (s *server) reqSwapPanes(cl *client, m wire.Msg) {
	// The two named panes swap in place, or a request carrying a dir and
	// no other pane swaps the focused pane with the neighbour focus-dir
	// would reach in that direction. Either way the rectangles keep their
	// shapes and the focused pane keeps its id and its focus.
	err := s.mutation(func() error {
		if m.Dir != "" && m.Other != "" {
			return fmt.Errorf("swap-panes takes dir or other, not both")
		}
		if m.Dir == "" && m.Other == "" {
			return fmt.Errorf("swap-panes needs a dir or an other pane")
		}
		if m.Dir != "" {
			return s.swapByDir(m.Dir)
		}
		return s.swapPanes(m.Target, m.Other)
	})
	s.afterMutation()
	s.reply(cl, m, nil, err)
}

// reqMovePane answers the move-pane action.
func (s *server) reqMovePane(cl *client, m wire.Msg) {
	// The pane named by target moves to the edge of the pane named by
	// other in dir and takes the focus.
	err := s.mutation(func() error { return s.movePane(m.Target, m.Other, m.Dir) })
	s.afterMutation()
	s.reply(cl, m, map[string]any{"pane": m.Target}, err)
}

// reqResizeSplit answers the resize-split action.
func (s *server) reqResizeSplit(cl *client, m wire.Msg) {
	err := s.mutation(func() error { return s.resizeSplit(m.Target, m.Other, m.Ratio) })
	if err == nil {
		s.clearZoom()
		s.syncSizes()
		s.pushSnapshot()
	}
	s.reply(cl, m, nil, err)
}

// reqSelectLayout answers the select-layout action.
func (s *server) reqSelectLayout(cl *client, m wire.Msg) {
	var name string
	err := s.mutation(func() error {
		var e error
		name, e = s.selectLayout(m.Layout)
		return e
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"layout": name}, err)
}

// reqScrollLayout answers the scroll-layout action: it toggles the active
// window's scroll flag, or sets it when the request names on, the same shape
// synchronize-panes uses. The flag is a layout change, so the mutation and
// afterMutation pair persists it and hands every client the new layout in one
// pass: the panes move, so a resize and a fresh snapshot both follow.
func (s *server) reqScrollLayout(cl *client, m wire.Msg) {
	var scroll bool
	err := s.mutation(func() error {
		var e error
		scroll, e = s.scrollLayout(m.On)
		return e
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"scroll": scroll}, err)
}

// reqFocus answers the focus action.
func (s *server) reqFocus(cl *client, m wire.Msg) {
	// A shelf member has no window focus to take: naming one moves the
	// shelf's active member instead, which is what the shelf float's n
	// and p keys and a rail shelf row send.
	if s.focusShelf(m.Target) {
		s.pushSnapshot()
		s.reply(cl, m, nil, nil)
		return
	}
	err := s.mutation(func() error { return s.setFocus(m.Target) })
	s.afterMutation()
	s.reply(cl, m, nil, err)
}

// reqFocusDir answers the focus-dir action.
func (s *server) reqFocusDir(cl *client, m wire.Msg) {
	err := s.mutation(func() error { return s.focusDir(m.Dir) })
	s.afterMutation()
	s.reply(cl, m, nil, err)
}

// reqNextPane answers the next-pane / prev-pane action.
func (s *server) reqNextPane(cl *client, m wire.Msg) {
	step := 1
	if m.Action == "prev-pane" {
		step = -1
	}
	err := s.mutation(func() error { return s.cyclePane(step) })
	s.afterMutation()
	s.reply(cl, m, nil, err)
}

// reqClosePane answers the close-pane action.
func (s *server) reqClosePane(cl *client, m wire.Msg) {
	err := s.mutation(func() error { return s.closePane(m.Target) })
	s.afterMutation()
	s.reply(cl, m, nil, err)
}

// reqShelvePane answers the shelve-pane action.
func (s *server) reqShelvePane(cl *client, m wire.Msg) {
	// The pane leaves its window's tree and joins the shelf: it keeps its
	// id, its state and its PTY, and gives up its rect and its focus.
	var id string
	err := s.mutation(func() error {
		var e error
		id, e = s.shelvePane(m.Target)
		return e
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"pane": id}, err)
}

// reqPopPane answers the pop-pane action.
func (s *server) reqPopPane(cl *client, m wire.Msg) {
	// The shelf member returns beside the focused pane, on the right, and
	// takes the focus. The tree change is the split path's own.
	var id string
	err := s.mutation(func() error {
		var e error
		id, e = s.popPane(m.Target)
		return e
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"pane": id}, err)
}

// reqPane answers the pane action.
func (s *server) reqPane(cl *client, m wire.Msg) {
	place, ok := s.findPane(m.Target)
	if !ok {
		s.reply(cl, m, nil, fmt.Errorf("no pane %q", m.Target))
		return
	}
	res := map[string]any{
		"id": m.Target, "workspace": place.WorkspaceID, "window": place.WindowID,
		"workspaceName": place.WorkspaceName, "windowName": place.WindowName,
	}
	if place.Saved {
		res["name"] = place.Name
		res["cwd"] = place.Cwd
	}
	s.reply(cl, m, res, nil)
}

// reqToggleFold answers the toggle-fold action.
func (s *server) reqToggleFold(cl *client, m wire.Msg) {
	unfolded, err := s.toggleFold(m.Target)
	if err == nil {
		s.pushSnapshot()
	}
	s.reply(cl, m, map[string]any{"target": m.Target, "unfolded": unfolded}, err)
}

// reqSetPaneName answers the set-pane-name action.
func (s *server) reqSetPaneName(cl *client, m wire.Msg) {
	err := s.mutation(func() error {
		if err := checkName(m.Name); err != nil {
			return err
		}
		// The pane map is written by adopt and close under s.mu, so this
		// mutation takes it for its own read and write.
		s.mu.Lock()
		defer s.mu.Unlock()
		ps := s.st.Panes[m.Target]
		if ps == nil {
			return fmt.Errorf("no pane %q", m.Target)
		}
		ps.Name = m.Name
		return nil
	})
	s.afterMutation()
	s.reply(cl, m, map[string]any{"pane": m.Target, "name": m.Name}, err)
}
