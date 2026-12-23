package websession

import (
	"dm/internal/layout"
	"dm/internal/wire"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// answer is what one request did: whether the picture changed, the reply body,
// and the refusal that keeps the reply honest.
type answer struct {
	changed bool
	res     any
	err     error
}

// request runs one req action. An action the fake does not serve returns the
// zero answer: no change, an empty reply.
func (s *Session) request(m wire.Msg) answer {
	switch m.Action {
	case "split":
		return s.split(m)
	case "close-pane":
		return s.closePane(m)
	case "set-rail":
		// The page asks for a width; the screen decides how much of it fits.
		s.rail = m.Index
		return answer{changed: true}
	case "focus":
		return s.focus(m)
	case "toggle-fold":
		return s.toggleFold(m)
	case "zoom-pane":
		return s.zoomPane()
	case "swap-panes":
		return s.swapPanes(m)
	case "synchronize-panes":
		if w := s.activeWindow(); w != nil {
			if m.On != nil {
				w.Sync = *m.On
			} else {
				w.Sync = !w.Sync
			}
			return answer{changed: true}
		}
		return answer{err: errNoWindow}
	case "select-layout":
		return s.selectLayout(m)
	case "focus-dir":
		return s.focusDir(m)
	case "next-pane", "prev-pane":
		return s.cyclePane(m)
	case "new-window":
		return s.newWindow(m)
	case "new-workspace":
		return s.newWorkspace(m)
	case "select-window":
		return s.selectWindow(m)
	case "next-window", "prev-window":
		return s.cycleWindow(m)
	case "next-workspace", "prev-workspace":
		return s.cycleWorkspace(m)
	case "close-window":
		return s.closeWindow(m)
	case "close-workspace":
		return s.closeWorkspace(m)
	case "replay":
		return s.replay(m)
	case "resize-split":
		return s.resizeSplit(m)
	}
	return answer{}
}

// reply sends the frame every request gets, so a client waiting on one is never
// left hanging.
func (s *Session) reply(m wire.Msg, a answer) {
	out := wire.Msg{Type: "resp", Action: m.Action, ID: m.ID, OK: a.err == nil}
	if a.err != nil {
		out.Error = a.err.Error()
	}
	if a.res != nil {
		if b, err := json.Marshal(a.res); err == nil {
			out.Res = b
		}
	}
	_ = wire.WriteMsg(s.conn, out)
}

var errNoWindow = errors.New("no active window")

// split adds a pane beside target in its own window and focuses it.
func (s *Session) split(m wire.Msg) answer {
	switch m.Dir {
	case "left", "right", "up", "down":
	default:
		return answer{err: fmt.Errorf("dir must be left, right, up or down")}
	}
	target := m.Target
	if target == "" {
		// The server resolves an empty target to the focus before it looks at
		// the tree. A split node also has an empty Pane field, so locating ""
		// would find the root split and replace the whole tree with it.
		w := s.activeWindow()
		if w == nil {
			return answer{err: errNoWindow}
		}
		target = w.Focus
	}
	ws, w, ok := s.locatePane(target)
	if !ok {
		return answer{err: fmt.Errorf("no pane %q", target)}
	}
	w.NextPane++
	id := w.ID + "p" + strconv.Itoa(w.NextPane)
	if !layout.SplitLeaf(w.Root, target, m.Dir, id, 0.5) {
		w.NextPane--
		return answer{err: fmt.Errorf("no pane %q", target)}
	}
	w.Layout = ""
	w.Focus = id
	s.activate(ws, w)
	s.zoom = ""
	return answer{changed: true, res: map[string]any{"pane": id}}
}

// resizeSplit sets the weights of the split between two adjacent panes. Ratio
// is the share the first pane keeps, clamped so both sides keep the smallest
// box a drag may leave. The rule is the server's, spelled with the layout
// helpers the fake already lays out with, so a divider drag lands where it does
// on a machine.
func (s *Session) resizeSplit(m wire.Msg) answer {
	if math.IsNaN(m.Ratio) || math.IsInf(m.Ratio, 0) {
		return answer{err: errors.New("bad ratio")}
	}
	if m.Target == "" || m.Other == "" || m.Target == m.Other {
		return answer{err: errors.New("resize-split needs two panes")}
	}
	for _, ws := range s.workspaces {
		for _, w := range ws.Windows {
			if !layout.FindLeaf(w.Root, m.Target) || !layout.FindLeaf(w.Root, m.Other) {
				continue
			}
			pa := layout.AncestorPath(w.Root, m.Target, nil)
			pb := layout.AncestorPath(w.Root, m.Other, nil)
			split := layout.LowestCommonAncestor(pa, pb)
			if split == nil || split.Pane != "" || len(split.Kids) != 2 {
				return answer{err: fmt.Errorf("panes %q and %q share no split", m.Target, m.Other)}
			}
			// The client hit-tests the pad with the tab bar's row free, so the
			// rect a drag measured is the one the ratio is taken against.
			area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railWidth())
			r, ok := layout.NodeRect(w.Root, split, area, s.pad())
			if !ok {
				return answer{err: fmt.Errorf("no rect for split of %q", m.Target)}
			}
			space := r.W
			if split.Dir != "row" {
				space = r.H
			}
			if space < 2 {
				return answer{err: fmt.Errorf("split between %q and %q is too small", m.Target, m.Other)}
			}
			// A pane box is border, padding, content, padding, border, and the
			// smallest content a drag may leave is 3 cells.
			minBox := 5 + 2*s.pad()
			ratio := m.Ratio
			if space < 2*minBox {
				ratio = 0.5
			} else {
				const eps = 1e-9
				lo := float64(minBox)/float64(space) + eps
				hi := 1 - float64(minBox)/float64(space) + eps
				ratio = math.Min(hi, math.Max(lo, ratio))
			}
			split.Sizes = []float64{ratio, 1 - ratio}
			s.zoom = ""
			return answer{changed: true}
		}
	}
	return answer{err: fmt.Errorf("no pane %q", m.Target)}
}

// closePane removes one pane. The last pane of a window takes the window with
// it, the way a shell exit does. A close that would empty the session is
// refused: a tour must not end the session it teaches.
func (s *Session) closePane(m wire.Msg) answer {
	id := m.Target
	if id == "" {
		w := s.activeWindow()
		if w == nil {
			return answer{err: errNoWindow}
		}
		id = w.Focus
	}
	_, w, ok := s.locatePane(id)
	if !ok {
		return answer{err: fmt.Errorf("no pane %q", id)}
	}
	ids := layout.AllPanes(w.Root)
	if len(ids) <= 1 {
		return s.closeWindow(wire.Msg{Target: w.ID})
	}
	at := 0
	for i, pid := range ids {
		if pid == id {
			at = i
		}
	}
	root, ok := layout.PruneLeaf(w.Root, id)
	if !ok {
		return answer{err: fmt.Errorf("no pane %q", id)}
	}
	w.Root = root
	w.Layout = ""
	if w.Focus == id {
		rest := layout.AllPanes(root)
		if at >= len(rest) {
			at = len(rest) - 1
		}
		w.Focus = rest[at]
	}
	s.zoom = ""
	return answer{changed: true}
}

// focus puts the focus on a pane anywhere in the session, which makes its
// window and its workspace active. A rail click, a tab click and a key
// therefore cannot disagree about what is in front.
func (s *Session) focus(m wire.Msg) answer {
	if m.Target == "" {
		return answer{}
	}
	ws, w, ok := s.locatePane(m.Target)
	if !ok {
		return answer{err: fmt.Errorf("no pane %q", m.Target)}
	}
	w.Focus = m.Target
	s.activate(ws, w)
	s.zoom = ""
	return answer{changed: true}
}

// toggleFold flips a workspace or a window anywhere in the session, so a rail
// caret reaches a window in a workspace that is not active.
func (s *Session) toggleFold(m wire.Msg) answer {
	id := m.Target
	if id == "" {
		// The window in front is the most specific thing an empty target can
		// name.
		w := s.activeWindow()
		if w == nil {
			return answer{err: errNoWindow}
		}
		id = w.ID
	}
	if ws, _ := s.findWorkspace(id); ws != nil {
		ws.Unfolded = !ws.Unfolded
		return answer{changed: true, res: map[string]any{"target": id, "unfolded": ws.Unfolded}}
	}
	if _, w, ok := s.locateWindow(id); ok {
		w.Unfolded = !w.Unfolded
		return answer{changed: true, res: map[string]any{"target": id, "unfolded": w.Unfolded}}
	}
	return answer{err: fmt.Errorf("no window or workspace %q", id)}
}

// zoomPane makes the focused pane cover its window, or puts the tiling back
// when it already does. One pane already fills the area, so the server answers
// that case with an empty zoom and changes nothing.
func (s *Session) zoomPane() answer {
	w := s.activeWindow()
	if w == nil {
		return answer{err: errNoWindow}
	}
	if len(layout.AllPanes(w.Root)) < 2 {
		s.zoom = ""
		return answer{res: map[string]any{"zoom": ""}}
	}
	if s.zoom == w.Focus {
		s.zoom = ""
	} else {
		s.zoom = w.Focus
	}
	return answer{changed: true, res: map[string]any{"zoom": s.zoom}}
}

// swapPanes trades the focused pane with its neighbour in dir. The ids travel
// with their content, so every rectangle keeps its shape.
func (s *Session) swapPanes(m wire.Msg) answer {
	w, other, err := s.neighborPane(m.Dir)
	if err != nil {
		return answer{err: err}
	}
	if !layout.Swap(w.Root, w.Focus, other) {
		return answer{err: errNoNeighbor(m.Dir, w.Focus)}
	}
	w.Layout = ""
	s.zoom = ""
	return answer{changed: true}
}

// selectLayout rebuilds the active window's tree as a preset over the same
// panes.
func (s *Session) selectLayout(m wire.Msg) answer {
	w := s.activeWindow()
	if w == nil {
		return answer{err: errNoWindow}
	}
	ids := layout.AllPanes(w.Root)
	if len(ids) < 2 {
		return answer{err: fmt.Errorf("select-layout needs at least two panes")}
	}
	name := m.Layout
	if name == "next" {
		name = presetOrder[0]
		for i, p := range presetOrder {
			if p == w.Layout {
				name = presetOrder[(i+1)%len(presetOrder)]
				break
			}
		}
	}
	// The client draws the window tab bar on row 0 and hit-tests with the
	// same helper, so the fake must keep that row free.
	area := layout.PaneAreaForWithTabBar(s.cols, s.rows, s.railWidth())
	root, ok := layout.ApplyPreset(w.Root, name, ids, area.W, area.H)
	if !ok {
		return answer{err: fmt.Errorf("unknown layout %q", name)}
	}
	w.Root = root
	w.Layout = name
	s.zoom = ""
	return answer{changed: true, res: map[string]any{"layout": name}}
}

// focusDir moves focus to the nearest pane in that direction, using the same
// geometry a click does.
func (s *Session) focusDir(m wire.Msg) answer {
	w, id, err := s.neighborPane(m.Dir)
	if err != nil {
		return answer{err: err}
	}
	w.Focus = id
	s.zoom = ""
	return answer{changed: true}
}

// neighborPane is the pane one step from the active window's focus in dir. The
// lookup and its two refusals are the same for a focus move and a swap.
func (s *Session) neighborPane(dir string) (*window, string, error) {
	w := s.activeWindow()
	if w == nil {
		return nil, "", errNoWindow
	}
	id := layout.Neighbor(s.activeRects(), w.Focus, dir)
	if id == "" {
		return nil, "", errNoNeighbor(dir, w.Focus)
	}
	return w, id, nil
}

// errNoNeighbor is the refusal for a direction no adjacent pane answers.
func errNoNeighbor(dir, focus string) error {
	return fmt.Errorf("no pane %s of %s", dir, focus)
}

// cyclePane moves focus to the next or previous pane in tree order.
func (s *Session) cyclePane(m wire.Msg) answer {
	w := s.activeWindow()
	if w == nil {
		return answer{err: errNoWindow}
	}
	ids := layout.AllPanes(w.Root)
	if len(ids) == 0 {
		return answer{err: errors.New("no panes")}
	}
	at := 0
	for i, id := range ids {
		if id == w.Focus {
			at = i
		}
	}
	step := 1
	if m.Action == "prev-pane" {
		step = -1
	}
	w.Focus = ids[(at+step+len(ids))%len(ids)]
	s.zoom = ""
	return answer{changed: true}
}

// replay answers with the pane's raw output ring. The client replays it through
// vt.ReplayRows at the pane's own rect to build scrollback.
func (s *Session) replay(m wire.Msg) answer {
	id := m.Target
	if id == "" {
		w := s.activeWindow()
		if w == nil {
			return answer{err: errNoWindow}
		}
		id = w.Focus
	}
	pn := s.panes[id]
	if pn == nil {
		return answer{err: fmt.Errorf("no pane %q", id)}
	}
	_ = wire.WriteMsg(s.conn, wire.Msg{Type: "replay", Target: id, Data: pn.ring.Bytes()})
	return answer{res: map[string]any{"pane": id}}
}
