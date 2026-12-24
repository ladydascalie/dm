// Package wire is the dm socket wire contract: the message envelope, the
// snapshot it carries and the length-prefixed frame both sides speak.
package wire

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"dm/internal/layout"
	"dm/internal/vt"
)

// RecordVersion is the version of the pane record stream: every record object
// the pane emits carries it as v, so a client refuses a stream it cannot read.
const RecordVersion = 1

// Msg is the single envelope for every dm socket, in both directions.
type Msg struct {
	Type   string `json:"type"`             // req resp attach keys resize snapshot bytes replay scrub status exit sizer record
	Action string `json:"action,omitempty"` // req action
	Target string `json:"target,omitempty"` // pane id
	Dir    string `json:"dir,omitempty"`    // left right up down
	Other  string `json:"other,omitempty"`  // resize-split, swap-panes, move-pane: the other pane id
	Msg    string `json:"msg,omitempty"`    // typed text, or the close frame's reason
	// Project is the explicit project name on new-workspace. Empty means the
	// new workspace inherits the project of the one it was created from.
	Project string `json:"project,omitempty"`
	Enter   bool   `json:"enter,omitempty"`
	// Paste is true when Msg is a pasted block, not a typed command line. The
	// pane frames the text for a program that asked for bracketed paste, so a
	// multi-line block arrives whole; a program that never asked gets the text
	// alone. A paste never carries its own Enter: it never submits.
	Paste bool `json:"paste,omitempty"`
	// Name names a window, a workspace or a pane for the set-pane-name
	// actions, and names the pane a split creates. Empty means the split
	// pane keeps the id as its label, the way an unnamed pane always has.
	Name string `json:"name,omitempty"`
	// Owner is the split request's owner label for the new pane: who owns it
	// once it joins the shelf. The value is free-form and sin owns its
	// vocabulary: dm stores and echoes it, and does not interpret the string.
	Owner  string `json:"owner,omitempty"`
	Window string `json:"window,omitempty"`
	Index  int    `json:"index,omitempty"`
	ID     int    `json:"id,omitempty"`
	Cwd    string `json:"cwd,omitempty"`
	FG     string `json:"fg,omitempty"` // terminal foreground the client detected
	// Tool is the secret register request: the program that prints the
	// value on stdout, op or pass.
	Tool string `json:"tool,omitempty"`
	// Ref is the secret register request: the reference the tool resolves,
	// an op:// URI or a store path. A reference is not a value.
	Ref string `json:"ref,omitempty"`
	// Upstream is the secret register request: the proxy upstream URL the
	// secret rides to.
	Upstream string `json:"upstream,omitempty"`
	// Header is the secret register request: the proxy header template,
	// {} marking the value slot.
	Header string `json:"header,omitempty"`
	// Path is the secret hydrate request: the file the value is written
	// to, out of band. Secret sync rides it too, with the mapping file to
	// apply; the file paths inside it resolve against its directory.
	Path string `json:"path,omitempty"`
	// Trust is the secret sync request: the sender's verdict that the
	// mapping may register secret blocks and read file blocks anywhere.
	// Nil means the sender did not decide: the server then trusts the
	// mapping only when it resolves under the operator's config
	// directory. dm secret sync sends its resolved verdict; dm exec sends
	// nothing and lets the server answer from the path.
	Trust *bool `json:"trust,omitempty"`
	// Env is the secret register request: extra environment entries the
	// fetch tool needs, as KEY=VALUE. Credential-named keys are refused.
	Env     []string `json:"env,omitempty"`
	BG      string   `json:"bg,omitempty"` // terminal background the client detected
	Ratio   float64  `json:"ratio,omitempty"`
	NoFocus bool     `json:"nofocus,omitempty"`
	// Shelf is the split request's verdict that the new pane never lands in
	// the grid: it keeps its id, its state and its PTY, and joins the shelf
	// with no rect and no window. The split is one request, so no client can
	// focus or type into the pane before it is set aside.
	Shelf bool `json:"shelf,omitempty"`
	// Group is the shelf group the split's new pane joins. A split with no
	// group leaves the pane in the default group, the one an ungrouped shelf
	// shows, so a session that never names a group looks as it always did.
	Group string `json:"group,omitempty"`
	// Argv is the program a new pane runs instead of a shell, program first.
	// The split, new-window and new-workspace actions carry it. Empty means
	// $SHELL -l.
	Argv []string `json:"argv,omitempty"`
	// Layout is the select-layout preset name: even-horizontal, even-vertical,
	// main-horizontal, main-vertical or tiled.
	Layout string `json:"layout,omitempty"`
	// On is the optional value of a switch action: synchronize-panes. Nil
	// toggles, true and false set the flag.
	On *bool `json:"on,omitempty"`
	// Sizing rides the server's sizer frame: true when this client sizes the
	// layout panes, false when it does not. It is a pointer so an explicit
	// false survives the frame, the way Trust does; a client that never
	// receives one keeps sizing its own terminals to the layout rect.
	Sizing *bool `json:"sizing,omitempty"`
	// Role rides the attach frame: empty is the sizing client, the TUI's
	// role, which joins the session's size and may claim a pane's pty.
	// RoleViewer subscribes instead: it receives the snapshot, the screens
	// and the bytes, and never sizes the session.
	Role string `json:"role,omitempty"`
	// Input rides the attach frame beside a viewer role: true lets the
	// viewer send keys, mouse reports, pastes and focus. A viewer without it
	// is read-only and is refused those, the way dm web --read-only refuses
	// writes. It means nothing to the sizing client, which always has input.
	Input bool `json:"input,omitempty"`
	// Control rides the attach frame beside a viewer role: true lets the
	// viewer run the topology and selection actions a multiplexer exposes,
	// split, close, new window, select window, rename and zoom. It never
	// allows a size: the bare resize, a pane claim and resize-split stay
	// refused for every viewer.
	Control bool `json:"control,omitempty"`
	// WebAddr and WebToken ride the web-restart request: the address and the
	// token the daemon rebinds its own web listener with. Empty means the
	// daemon's configured web-addr and the session's web.token, the way
	// `dm web` resolves both.
	WebAddr  string `json:"webAddr,omitempty"`
	WebToken string `json:"webToken,omitempty"`

	Cols int `json:"cols,omitempty"`
	Rows int `json:"rows,omitempty"`
	// Float is the client chosen id of a floating command pane. It rides the
	// request that opens one and the frames the server sends for it.
	Float string `json:"float,omitempty"`

	Keys []byte `json:"keys,omitempty"`
	Data []byte `json:"data,omitempty"`
	// VTSnap is a pane's visible terminal state. It travels beside Data:
	// Data stays the replay action's raw ring, while a screen reply carries
	// the snapshot. The server passes it through untouched.
	VTSnap *vt.Snapshot `json:"vtsnap,omitempty"`
	// Seq is the pane's publish count. A bytes frame carries the count after
	// its own forward; a picture carries the count it had when it was taken,
	// under the same lock, so the two are comparable. A receiver may drop a
	// byte only when its Seq is at or before the picture's: then the picture
	// was taken after the pane wrote the byte to its VT and already carries
	// it. A byte after the picture's Seq is live and must be delivered. Zero
	// is a pane that predates the field, where nothing is provable.
	Seq uint64 `json:"seq,omitempty"`
	// Range rides a replay reply: the slice of the pane's ring the frame
	// carries. It is nil when the request asked for the whole ring, so that
	// reply stays the frame it always was.
	Range *ReplayRange `json:"range,omitempty"`
	// Stamp rides a bytes frame that a client asked to have stamped. It is a
	// pointer so a frame nobody asked about carries no key at all: the hot
	// path marshals exactly what it always did, and a nil stamp is the whole
	// of the opt-in's cost when it is off.
	Stamp *ChunkStamp `json:"stamp,omitempty"`
	// Rec is one record of a pane's record stream, on a "record" frame. It is
	// the pane's own JSON object, passed through untouched: a renderer reads
	// the record, not a copy of it, so the envelope never restates its shape.
	Rec json.RawMessage `json:"rec,omitempty"`

	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
	// Exit is the pane wait reply's exit code. Nil when no code could be
	// observed: the children fallback or a dead shell.
	Exit *int `json:"exit,omitempty"`
	// WaitReason is how the pane's wait action ended: mark (the OSC 133 D
	// mark carried the code), children (the shell's foreground child went
	// away) or dead (the pane's shell exited). A pane older than the wait
	// that starts on the next command also reports idle, its one answer for
	// a markless pane with nothing running. Empty on every other frame.
	WaitReason string    `json:"waitReason,omitempty"`
	Snap       *Snapshot `json:"snap,omitempty"`
	// Lines is the pane read reply. It stays in the envelope because pane
	// daemons outlive servers, and moving it would break every old pane.
	Lines []string `json:"lines,omitempty"`
	// Count is the history request: how many rows above the screen.
	Count int `json:"count,omitempty"`
	// History is the set-history request: the ring budget in bytes the pane
	// must resize to. The pane validates it against its own range and refuses
	// anything outside, so a stale server cannot talk it past the limit.
	History int `json:"history,omitempty"`
	// Offset is the replay request: the byte offset in the pane's stream to
	// start from. It is a pointer because nil asks for the whole ring while
	// an explicit 0 is a real offset, the pane's first byte.
	Offset *int `json:"offset,omitempty"`
	// Frames is the alt-frames reply: the pictures a program on the alternate
	// screen painted, oldest first, each as the rows it showed with trailing
	// blanks trimmed. A pane keeps at most its own bound of them and answers
	// empty when the program never painted one, so a reader never has to tell
	// an empty scrollback from a refusal.
	Frames [][]string      `json:"frames,omitempty"`
	St     *Status         `json:"st,omitempty"`
	Res    json.RawMessage `json:"res,omitempty"`
}

// ActionAltFrames is the pane request that answers with the pictures a program
// on the alternate screen painted. A pane daemon outlives the server that dials
// it, so the name is the contract between them, and both sides read it here.
const ActionAltFrames = "alt-frames"

// ChunkStamp is one chunk's position in time as it crosses the pipeline.
// Produced is set where the pane's write loop takes the bytes and Enqueued where
// the server queues the frame for one client; both ride the wire, so a client
// measures the two legs it can see. Written is when that client's socket write
// returns, and Decoded when the client read the frame. Neither can ride this
// frame: the stamp is marshalled before the write that would fill Written, and
// the reader has its own clock. Written is therefore summed into the stats
// reply's stage block, and Decoded is taken by the reading client.
//
// So the field carries two stages on the wire and the other two are recorded
// where they happen. A reader comparing the halves must not expect all four in
// one object.
//
// The times are nanoseconds since the unix epoch, the same base the producer's
// own stamp uses, so a rig can subtract one stage from another across the three
// processes on one host. Clock steps are possible; a step backwards shows up as
// a stage that ran before the one ahead of it, which is why Takes refuses an
// order the pipeline cannot produce rather than reporting a negative. The four
// stages are read where they are taken and never re-derived later.
type ChunkStamp struct {
	// Seq orders the chunks of one pane, so a reader can say which frame a
	// stage belongs to when two panes interleave.
	Seq uint64 `json:"seq"`
	// Produced is when the pane took the bytes to publish.
	Produced int64 `json:"produced"`
	// Enqueued is when the server put this frame in this client's queue.
	Enqueued int64 `json:"enqueued,omitempty"`
	// Written is when the socket write of this frame returned. It is filled on
	// the writer's own copy after the frame left, so it never travels with
	// this frame; the stats reply carries its sum.
	Written int64 `json:"written,omitempty"`
	// Decoded is when a client read the frame. It never crosses the wire: a
	// client sets it on its own copy for its own reading.
	Decoded int64 `json:"decoded,omitempty"`
}

// Takes reports whether the stamp carries the two stages that ride the wire, in
// the order the pipeline produces them, so a reader that subtracts them cannot
// report a negative. A stamp a stage has not reached carries a zero there, and
// subtracting that would call the stage instantaneous rather than missing.
func (s *ChunkStamp) Takes() bool {
	return s != nil && s.Produced > 0 && s.Enqueued >= s.Produced
}

// TakesThrough reports whether the stamp carries its wire stages AND a decode
// time at or after the enqueue. It is the one rule a reader applies to a stamp
// it has just decoded, so the client and the server do not each keep a copy of
// "the stages are in order": Takes holds the wire half and this adds the
// reader's own leg, in the same place.
func (s *ChunkStamp) TakesThrough(decoded int64) bool {
	return s.Takes() && decoded >= s.Enqueued
}

// ReplayRange is the slice of a pane's ring a replay reply carries.
type ReplayRange struct {
	// Offset is the absolute byte index in the pane's stream where the
	// returned bytes start. It is 0 for the pane's first byte.
	Offset int `json:"offset"`
	// Bytes is how many bytes the reply carries from that offset.
	Bytes int `json:"bytes"`
	// Clamped is true when the request named an offset older than the ring
	// still holds: the reply starts at the oldest retained byte, so the
	// viewer knows it missed the stream before it.
	Clamped bool `json:"clamped,omitempty"`
}

type Status struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// App is the reporting program from app= in the wire format. It is display
	// only: the rail uses it as a label when the pane has no recorded name.
	App string `json:"app,omitempty"`
	// Kind is the optional kind= word from OSC 7501: a short wire token that
	// names what sort of pane this is, such as gate. It is never free text;
	// ParseStatus drops a value that is not one.
	Kind string `json:"kind,omitempty"`
}

type PaneInfo struct {
	ID      string      `json:"id"`
	Status  string      `json:"status,omitempty"`
	Message string      `json:"message,omitempty"`
	Title   string      `json:"title,omitempty"`
	Name    string      `json:"name,omitempty"`
	Rect    layout.Rect `json:"rect"`
	// Cols and Rows are the pane's grid in cells: the size its bytes are
	// encoded for. A sizing client's claim moves them without moving Rect, and
	// a reflow moves them, so a viewer sizes its terminal from these and never
	// from a picture. Zero means no grid is known, and a reader falls back to
	// Rect.
	Cols    int  `json:"cols,omitempty"`
	Rows    int  `json:"rows,omitempty"`
	Dead    bool `json:"dead,omitempty"`
	Restart bool `json:"restart,omitempty"`
	// Alt is true when the pane's program is on the alternate screen, so the
	// terminal has no scrollback for it and the wheel belongs to the program.
	Alt bool `json:"alt,omitempty"`
	// Mouse is true when the program asked for mouse reporting.
	Mouse bool `json:"mouse,omitempty"`
	// Paste is true when the program asked for bracketed paste, so a paste
	// must arrive framed by the 200~ and 201~ markers. A program that never
	// asked gets the text alone: its line editor would read the markers as
	// keys and leave their tail on the line.
	Paste bool `json:"paste,omitempty"`
	// Shelf is true for a shelved pane: it keeps its id, its state and its
	// PTY, but it is in no window's tree, so Rect is zero and no walk that
	// feeds geometry may count it.
	Shelf bool `json:"shelf,omitempty"`
	// Group is the shelf group the pane belongs to. Empty is the default
	// group, which holds every pane no split gave a group.
	Group string `json:"group,omitempty"`
	// Owner is inherited from the pane's state. The value is free-form and
	// sin owns its vocabulary: dm carries it and knows nothing about it.
	Owner string `json:"owner,omitempty"`
	// Kind is the pane's optional kind= word from OSC 7501: a short wire token
	// the server copies from the pane status, never free text. Empty means the
	// pane reported none.
	Kind string `json:"kind,omitempty"`
}

// CloseRestart is the Msg a close frame carries when the server is leaving on
// purpose and the panes stay up. The client reconnects instead of quitting, and
// a client with a binary to exec hands the process over to it before it dials,
// so one restart is where an upgrade lands on both sides of the socket.
const CloseRestart = "restart"

// RoleViewer is the attach frame's role for a subscription: the client
// receives the session and never sizes it. An empty role is the sizing client,
// which is the TUI's role and keeps the behaviour it always had.
const RoleViewer = "viewer"

// StreamVersion is the version of the session stream: the shape one attach
// snapshot and every frame after it speak. Additive fields are allowed inside a
// version; a breaking change bumps it, and a client refuses a version it does
// not know and names the version it saw.
const StreamVersion = 1

// StreamVersionOK reports whether v is a version this build speaks. Zero is
// version 1: a snapshot built before the version field existed carries the same
// shape.
func StreamVersionOK(v int) bool { return v == 0 || v == StreamVersion }

// ShelfFoldTarget is the toggle-fold target of the rail's shelf section, the
// way ProjectTargetPrefix marks a project name.
const ShelfFoldTarget = "shelf"

// ProjectTargetPrefix marks a toggle-fold target as a project name rather than
// a workspace or window id.
const ProjectTargetPrefix = "project:"

// ShelfGroupTargetPrefix marks a toggle-fold target as a shelf group name. The
// name follows the prefix, and the prefix alone names the default group, whose
// name is the empty string.
const ShelfGroupTargetPrefix = "shelfgroup:"

// ShelfGroupTarget is the toggle-fold target of a shelf group.
func ShelfGroupTarget(group string) string { return ShelfGroupTargetPrefix + group }

// ShelfGroupIsFolded reports whether a shelf group is folded. A group absent
// from folds takes the default: the unnamed group is unfolded and every named
// group is folded. An explicit false in the map unfolds a named group.
func ShelfGroupIsFolded(folds map[string]bool, group string) bool {
	if folded, ok := folds[group]; ok {
		return folded
	}
	return group != ""
}

// AllPane is one pane anywhere in the session, for a sidebar that lists the
// whole fleet. Panes stays the active window; All is everything, grouped by
// workspace then window in tree order.
type AllPane struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
	Agent   bool   `json:"agent"`
	App     string `json:"app,omitempty"`
	Branch  string `json:"branch,omitempty"`
	// Title is the pane program's OSC window title, empty when it never set
	// one. It is the shell's name, not the user's: a rename does not touch it.
	Title string `json:"title,omitempty"`
	// StatusChangedAt is when the agent status last moved, in unix seconds. It
	// is zero when the server has seen no change, so a rail can tell a fresh
	// pane from a long-idle one.
	StatusChangedAt int64 `json:"statusChangedAt,omitempty"`
	// SessionFile is the file the pane's agent writes its structured session
	// to, as the agent reported on OSC 7502. SessionID is the id that file
	// holds. Both belong to the running pane: they are not persisted, so a
	// restart starts a new session.
	SessionFile string `json:"sessionFile,omitempty"`
	SessionID   string `json:"sessionID,omitempty"`
	// Cwd is the pane's working directory. Root is the repository's toplevel
	// for that directory, empty outside git.
	Cwd  string `json:"cwd,omitempty"`
	Root string `json:"root,omitempty"`
	// Worktree is the linked worktree's folder name; empty for the main
	// checkout or a directory outside git.
	Worktree string `json:"worktree,omitempty"`
	// InRepo is true when the pane's directory is inside a git repository, so
	// the rail can tell a clean tree from a directory git never saw.
	InRepo bool `json:"inRepo,omitempty"`
	// Dirty is true when a tracked file has an uncommitted change. Added and
	// Deleted count the lines the working tree gains and loses against HEAD.
	Dirty   bool `json:"dirty,omitempty"`
	Added   int  `json:"added,omitempty"`
	Deleted int  `json:"deleted,omitempty"`
	// Head is the short sha of the commit HEAD names, and HeadSubject its
	// subject. Both are empty on an unborn HEAD, which has no commit yet.
	Head        string `json:"head,omitempty"`
	HeadSubject string `json:"headSubject,omitempty"`
	// Upstream is the full ref the branch tracks, such as origin/main. It is
	// empty when the branch tracks nothing. Ahead and Behind count the commits
	// HEAD has that the upstream does not, and the reverse.
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead,omitempty"`
	Behind   int    `json:"behind,omitempty"`
	// Files counts the files the working tree changes against HEAD, so a
	// reader can tell one edited line from a hundred edited files.
	Files int `json:"files,omitempty"`
	// FileNames lists the changed paths in the order git prints them, capped
	// at 16 whole names. Files still counts every changed file, so a reader can
	// say how many the list leaves out. A binary file's path is listed even
	// though its line counts are empty.
	FileNames []string `json:"fileNames,omitempty"`
	// WindowUnfolded is the rail fold state of the pane's window.
	WindowUnfolded bool `json:"windowUnfolded,omitempty"`
	// WorkspaceUnfolded is the rail fold state of the pane's workspace.
	WorkspaceUnfolded bool   `json:"workspaceUnfolded,omitempty"`
	Workspace         string `json:"workspace"`
	WorkspaceName     string `json:"workspaceName"`
	// Project is the pane's workspace project name. Empty means no project.
	Project string `json:"project,omitempty"`
	// ProjectAccent is the accent slot the server pinned for the pane's
	// project. ProjectAccentSet marks a carried slot, because zero is a
	// valid slot and the flag is what tells it from a snapshot that predates
	// the field.
	ProjectAccent    int  `json:"projectAccent,omitempty"`
	ProjectAccentSet bool `json:"projectAccentSet,omitempty"`
	// ProjectFolded is true when the rail folds the whole project group.
	ProjectFolded bool   `json:"projectFolded,omitempty"`
	Window        string `json:"window"`
	WindowName    string `json:"windowName"`
	// WindowNamed is true when the user set the window's name with
	// rename-window.
	WindowNamed     bool `json:"windowNamed,omitempty"`
	Focus           bool `json:"focus,omitempty"`
	WorkspaceActive bool `json:"workspaceActive,omitempty"`
	WindowActive    bool `json:"windowActive,omitempty"`
	// Shelf is true for a pane set aside. A shelved pane keeps its id, its
	// PTY and its state, but it is in no window's tree, so Workspace and
	// Window stay empty: the flag is the whole of its place.
	Shelf bool `json:"shelf,omitempty"`
	// Group is the shelf group the pane belongs to, empty for the default
	// group and for a pane in a window.
	Group string `json:"group,omitempty"`
	// Owner is inherited from the pane's state. The value is free-form and
	// sin owns its vocabulary: dm carries it and knows nothing about it.
	Owner string `json:"owner,omitempty"`
	// Kind is the pane's optional kind= word from OSC 7501: a short wire token
	// the server copies from the pane status, never free text. Empty means the
	// pane reported none.
	Kind string `json:"kind,omitempty"`
}

// WindowInfo is one window in the active workspace: its id, its name, whether
// the user named it, and the preset layout the client draws it with.
type WindowInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Named bool   `json:"named,omitempty"`
	// Layout is the preset select-layout last applied to this window: one of
	// even-horizontal, even-vertical, main-horizontal, main-vertical or
	// tiled. Empty means manual edits own the tree.
	Layout string `json:"layout,omitempty"`
	// Scroll says the window is drawn as a horizontal strip of columns, one
	// pane per column, rather than from its split tree. The rail and the
	// switcher read it so a window can be labelled apart from its preset.
	Scroll bool `json:"scroll,omitempty"`
}

type Snapshot struct {
	// Version is the stream shape this snapshot speaks. The server stamps
	// every snapshot with StreamVersion, and a client refuses a version it
	// does not know.
	Version   int          `json:"version,omitempty"`
	Session   string       `json:"session"`
	Workspace string       `json:"workspace"`
	Windows   []WindowInfo `json:"windows"`
	// WindowLabel is the client's window label template. The server leaves it
	// empty; the client sets it from config before drawing.
	WindowLabel string `json:"-"`
	// ShelfBottom is the client's shelf placement: true pins the shelf section
	// to the bottom of the sidebar while the tree fits, false lets the shelf
	// follow the tree. The server leaves it false; the client sets it from
	// config before drawing, the way WindowLabel is set.
	ShelfBottom  bool       `json:"-"`
	ActiveWindow int        `json:"activeWindow"`
	Panes        []PaneInfo `json:"panes"`
	// All lists every pane in the session; Panes is the active window only.
	All []AllPane `json:"all,omitempty"`
	// Rail is the effective sidebar width the server used. RailWant is the
	// requested width before the screen clamp; zero hides the rail.
	Rail     int    `json:"rail"`
	RailWant int    `json:"railWant"`
	Focus    string `json:"focus"`
	// Zoom is the zoomed pane id, empty when no pane is zoomed. Panes still
	// carry their layout rectangles: the rail and the switcher read them.
	Zoom string `json:"zoom,omitempty"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	// Pad is the pane padding the server laid the layout out with: the blank
	// cells between a pane's border and its content. The server owns the
	// value and the client draws and hit-tests with it.
	Pad int `json:"pad"`
	// Fold is the fold a new window gets and FoldKnown says the server
	// published it. The client cannot read this from its own config: the
	// server applies the value to every new window, and the two files may
	// differ after an edit the server has not reloaded.
	Fold      bool         `json:"fold,omitempty"`
	FoldKnown bool         `json:"foldKnown,omitempty"`
	Root      *layout.Node `json:"root"`
	// Sync is the active window's synchronize-panes flag, so the client can
	// paint the focus chip's sync mark.
	Sync bool `json:"sync,omitempty"`
	// Scroll is the active window's scroll-layout flag: the window is drawn as
	// a horizontal strip of columns, one pane per column, instead of from its
	// split tree. The camera offset is the client's, so no other field rides
	// the wire.
	Scroll bool `json:"scroll,omitempty"`
	// Web is true while the session daemon serves its web page. A client
	// cannot read this from its own config: the listener belongs to the
	// daemon, and a reload may have flipped web-auto after it started.
	Web bool `json:"web,omitempty"`
	// ShelfActive indexes the shelved pane the shelf shows, in the order the
	// shelved panes appear in Panes. It is session-wide, not per client: two
	// clients share one active member. Zero covers both "no shelf" and "the
	// first member".
	ShelfActive int `json:"shelfActive,omitempty"`
	// ShelfFolded hides the rail's shelf rows, the way a window's fold hides
	// its panes.
	ShelfFolded bool `json:"shelfFolded,omitempty"`
	// ShelfGroupFolded is the set of shelf group names whose rows the rail
	// hides. A name absent from the map takes the default: the unnamed group
	// is unfolded, so an ungrouped shelf lists its members, and a named group
	// is folded, so sin's rows wait one press away. Nil is a session that
	// never folded a group.
	ShelfGroupFolded map[string]bool `json:"shelfGroupFolded,omitempty"`
	// Ask is every question the session lists: the open ones and the answered
	// ones not yet closed, oldest first. It is the flattened wire shape, so a
	// client that attaches mid-question draws the open ones at once. The
	// answer rides the ask-list reply, not the snapshot.
	Ask []Ask `json:"ask,omitempty"`
	// Form is every form the session lists, oldest first, the answered ones
	// included: unlike ask, the snapshot carries the answer, so a client that
	// attaches mid-form or after it paints the outcome without a second call.
	Form []Form `json:"form,omitempty"`
}

// Ask is one listed question set as the snapshot carries it: who asked, which
// tool call it belongs to, and the questions. It is flattened, so the answer
// and the pane's rendering state stay out of the snapshot.
type Ask struct {
	ID         string        `json:"id"`
	Pane       string        `json:"pane"`
	ToolCallID string        `json:"toolCallId"`
	At         time.Time     `json:"at"`
	Questions  []AskQuestion `json:"questions"`
}

// AskQuestion is one question of a listed ask, with the same field names as the
// ask package's Question.
type AskQuestion struct {
	Question    string      `json:"question"`
	Header      string      `json:"header"`
	MultiSelect bool        `json:"multiSelect,omitempty"`
	Options     []AskOption `json:"options"`
}

// AskOption is one choice of a listed question, with the same field names as
// the ask package's Option.
type AskOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

// Form is one listed form as the snapshot carries it: what asked, which fields
// the form declares and the answer once the reader gave one. It is flattened,
// so the pane's rendering state stays out of the snapshot.
type Form struct {
	ID      string      `json:"id"`
	Pane    string      `json:"pane"`
	Title   string      `json:"title,omitempty"`
	AskedBy string      `json:"askedBy"`
	At      time.Time   `json:"at"`
	Fields  []FormField `json:"fields"`
	// Answer is the reader's reply, nil while the form is open. It stays in the
	// snapshot so a client that attaches after the submit paints the outcome.
	Answer *FormAnswer `json:"answer,omitempty"`
}

// FormField is one field of a listed form, with the same field names as the
// form package's Field. Value keeps its JSON type: a string, an integer, a
// boolean or a list of labels, following the kind.
type FormField struct {
	Name      string       `json:"name"`
	Kind      string       `json:"kind"`
	Label     string       `json:"label,omitempty"`
	Value     any          `json:"value,omitempty"`
	Required  bool         `json:"required,omitempty"`
	MaxLength *int         `json:"maxLength,omitempty"`
	Min       *int         `json:"min,omitempty"`
	Max       *int         `json:"max,omitempty"`
	Step      *int         `json:"step,omitempty"`
	Options   []FormOption `json:"options,omitempty"`
	Text      string       `json:"text,omitempty"`
	// Section is the tab the field sits under, empty when the form draws no
	// tabs. It never reaches the answer.
	Section string `json:"section,omitempty"`
}

// FormOption is one label a choice or a multi field offers. It is a bare
// string, the way the form package's Option is: the answer carries the label
// back, so an index never crosses the wire.
type FormOption string

// FormAnswer is the reader's reply to a listed form, with the same field names
// as the form package's Answer. Values is keyed by field name.
type FormAnswer struct {
	At     time.Time      `json:"at"`
	Cancel bool           `json:"cancel,omitempty"`
	Values map[string]any `json:"values,omitempty"`
}

// MaxFrame is the largest frame the socket accepts, four bytes of length plus
// the payload.
const MaxFrame = 16 << 20

// WriteMsg writes m to w as a big-endian length prefix followed by its JSON.
func WriteMsg(w io.Writer, m Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > MaxFrame {
		return fmt.Errorf("payload %d bytes exceeds MaxFrame %d", len(b), MaxFrame)
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(b)))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ReadMsg reads one framed message from r.
func ReadMsg(r io.Reader) (Msg, error) {
	var m Msg
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return m, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if n == 0 || n > MaxFrame {
		return m, fmt.Errorf("bad frame length %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, errors.New("bad json: " + err.Error())
	}
	return m, nil
}
