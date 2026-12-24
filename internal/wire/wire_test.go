package wire_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dm/internal/testutil"
	"dm/internal/wire"
)

// TestAttachRoleRoundTrip proves the attach frame carries the role, the input
// rights and the control right, and that a sizing client's frame leaves all
// three out, so the TUI's frame is the one it always sent.
func TestAttachRoleRoundTrip(t *testing.T) {
	viewer, err := wire.ReadMsg(bytes.NewReader(testutil.Frame(t,
		`{"type":"attach","cols":100,"rows":30,"role":"viewer","input":true,"control":true}`)))
	if err != nil {
		t.Fatalf("viewer attach: %v", err)
	}
	if viewer.Role != wire.RoleViewer || !viewer.Input || !viewer.Control {
		t.Fatalf("viewer attach read back as role %q input %v control %v", viewer.Role, viewer.Input, viewer.Control)
	}
	sizer, err := wire.ReadMsg(bytes.NewReader(testutil.Frame(t,
		`{"type":"attach","cols":100,"rows":30}`)))
	if err != nil {
		t.Fatalf("sizer attach: %v", err)
	}
	if sizer.Role != "" || sizer.Input || sizer.Control {
		t.Fatalf("sizer attach read back as role %q input %v control %v", sizer.Role, sizer.Input, sizer.Control)
	}
	b, err := json.Marshal(wire.Msg{Type: "attach", Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("role")) || bytes.Contains(b, []byte("input")) {
		t.Fatalf("a sizing client's attach frame grew a field: %s", b)
	}
}

// TestStreamVersionRoundTrip: the snapshot carries the version, and a version
// this build does not speak still parses with the number a client names.
func TestStreamVersionRoundTrip(t *testing.T) {
	b, err := json.Marshal(wire.Snapshot{Version: wire.StreamVersion})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"version":1`)) {
		t.Fatalf("snapshot %s carries no version", b)
	}
	var got wire.Snapshot
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !wire.StreamVersionOK(got.Version) {
		t.Fatalf("version %d is refused by the build that wrote it", got.Version)
	}
	// Zero is version 1: a snapshot built before the field existed.
	if !wire.StreamVersionOK(0) {
		t.Fatal("a snapshot with no version was refused")
	}
	unknown := wire.StreamVersion + 1
	if wire.StreamVersionOK(unknown) {
		t.Fatalf("version %d was accepted", unknown)
	}
	raw, err := json.Marshal(map[string]int{"version": unknown})
	if err != nil {
		t.Fatal(err)
	}
	var old wire.Snapshot
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if wire.StreamVersionOK(old.Version) {
		t.Fatalf("an unknown version reached a reader as %d", old.Version)
	}
}

// A pane daemon outlives the server, so the read reply must keep its shape.
func TestReadReplyStaysBackwardCompatible(t *testing.T) {
	old, err := wire.ReadMsg(bytes.NewReader(testutil.Frame(t, `{"type":"resp","lines":["a","b"]}`)))
	if err != nil || len(old.Lines) != 2 || old.Lines[1] != "b" {
		t.Fatalf("old read reply: %+v %v", old, err)
	}
	req, err := wire.ReadMsg(bytes.NewReader(testutil.Frame(t, `{"type":"req","action":"history","count":7}`)))
	if err != nil || req.Count != 7 || req.Lines != nil {
		t.Fatalf("history request: %+v %v", req, err)
	}
}

func TestAllPaneWorkspaceUnfoldedRoundTrip(t *testing.T) {
	p := wire.AllPane{WorkspaceUnfolded: true}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var p2 wire.AllPane
	if err := json.Unmarshal(b, &p2); err != nil {
		t.Fatal(err)
	}
	if !p2.WorkspaceUnfolded {
		t.Fatal("WorkspaceUnfolded lost in round trip")
	}

	p.WorkspaceUnfolded = false
	b, err = json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("workspaceUnfolded")) {
		t.Fatal("workspaceUnfolded key present when false")
	}
}

// TestAllPaneShelfRoundTrip proves the shelf mark survives the fleet list, and
// that a live pane leaves the key out: a page reading an old server and a page
// reading a live row must both see no shelf.
func TestAllPaneShelfRoundTrip(t *testing.T) {
	b, err := json.Marshal(wire.AllPane{ID: "w1p1", Shelf: true})
	if err != nil {
		t.Fatal(err)
	}
	var p wire.AllPane
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if !p.Shelf || p.ID != "w1p1" {
		t.Fatalf("round trip = %+v, want the shelf mark kept", p)
	}
	if p.Workspace != "" || p.Window != "" {
		t.Fatalf("a shelved row gained a place: %+v", p)
	}

	b, err = json.Marshal(wire.AllPane{ID: "w1p1"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("shelf")) {
		t.Fatalf("a live row carries the shelf key: %s", b)
	}
}

// TestShelfGroupWire proves a split's group and a shelved pane's group ride the
// wire, that an ungrouped pane leaves the key out, and that a group absent from
// the fold map takes the default: the unnamed group unfolded and a named group
// folded.
func TestShelfGroupWire(t *testing.T) {
	b, err := json.Marshal(wire.Msg{Type: "req", Action: "split", Shelf: true, Group: "sin"})
	if err != nil {
		t.Fatal(err)
	}
	var m wire.Msg
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if !m.Shelf || m.Group != "sin" {
		t.Fatalf("split round trip = %+v, want the group kept", m)
	}
	b, err = json.Marshal(wire.PaneInfo{ID: "w1p1", Shelf: true, Group: "sin"})
	if err != nil {
		t.Fatal(err)
	}
	var p wire.PaneInfo
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Group != "sin" {
		t.Fatalf("pane round trip = %+v, want the group kept", p)
	}
	b, err = json.Marshal(wire.PaneInfo{ID: "w1p1", Shelf: true})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"group"`)) {
		t.Fatalf("an ungrouped pane carries the group key: %s", b)
	}

	folds := map[string]bool{"dev": false}
	tests := []struct {
		group string
		want  bool
	}{
		{"", false},
		{"sin", true},
		{"dev", false},
	}
	for _, tc := range tests {
		if got := wire.ShelfGroupIsFolded(folds, tc.group); got != tc.want {
			t.Fatalf("ShelfGroupIsFolded(%q) = %v, want %v", tc.group, got, tc.want)
		}
	}
	if got := wire.ShelfGroupIsFolded(nil, "sin"); !got {
		t.Fatal("a named group with no fold map answers unfolded")
	}
	if got := wire.ShelfGroupIsFolded(nil, ""); got {
		t.Fatal("the default group with no fold map answers folded")
	}
	if got := wire.ShelfGroupTarget("sin"); got != "shelfgroup:sin" {
		t.Fatalf("ShelfGroupTarget = %q, want shelfgroup:sin", got)
	}
	if got := wire.ShelfGroupTarget(""); got != "shelfgroup:" {
		t.Fatalf("ShelfGroupTarget of the default group = %q, want the bare prefix", got)
	}

	// A snapshot with no fold map leaves the key out.
	b, err = json.Marshal(wire.Snapshot{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("shelfGroupFolded")) {
		t.Fatalf("an unfolded shelf carries the key: %s", b)
	}
}

// TestTermColoursRoundTrip proves the detected pair survives the framing with
// its exact strings, and that an unset pair leaves both keys out of the JSON.
func TestTermColoursRoundTrip(t *testing.T) {
	in := wire.Msg{Type: "req", Action: "term-colours",
		FG: "rgb:ffff/0000/1234", BG: "#aabbcc"}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.FG != in.FG || out.BG != in.BG {
		t.Fatalf("round trip = %q/%q, want %q/%q", out.FG, out.BG, in.FG, in.BG)
	}

	b, err := json.Marshal(wire.Msg{Type: "req", Action: "term-colours"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["fg"]; ok {
		t.Fatalf("unset pair kept the fg key: %s", b)
	}
	if _, ok := m["bg"]; ok {
		t.Fatalf("unset pair kept the bg key: %s", b)
	}
}

// TestSnapshotPadRoundTrip proves the padding the server publishes survives
// the frame with its value, and that 0 travels as a real value: the client
// must draw with it, not fall back to a default.
func TestSnapshotPadRoundTrip(t *testing.T) {
	for _, pad := range []int{0, 2} {
		in := wire.Snapshot{Session: "s", Cols: 80, Rows: 24, Pad: pad}
		var buf bytes.Buffer
		if err := wire.WriteMsg(&buf, wire.Msg{Type: "snapshot", Snap: &in}); err != nil {
			t.Fatal(err)
		}
		out, err := wire.ReadMsg(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if out.Snap == nil || out.Snap.Pad != pad {
			t.Fatalf("pad %d round trip = %+v, want %d", pad, out.Snap, pad)
		}
		if out.Snap.Cols != 80 || out.Snap.Rows != 24 {
			t.Fatalf("snapshot fields lost beside pad: %+v", out.Snap)
		}
	}
}

// TestFloatRoundTrip proves the float id survives the frame in both directions
// and that an unset id leaves the key out.
func TestFloatRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	in := wire.Msg{Type: "bytes", Target: "f1", Float: "f1", Data: []byte("hi")}
	if err := wire.WriteMsg(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Float != "f1" || out.Target != "f1" {
		t.Fatalf("round trip float/target = %q/%q, want f1/f1", out.Float, out.Target)
	}

	b, err := json.Marshal(wire.Msg{Type: "keys", Target: "f1"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["float"]; ok {
		t.Fatalf("unset float kept the key: %s", b)
	}
}

// TestSetHistoryRoundTrip proves the ring budget survives the frame and that an
// unset budget leaves the key out, so a zero never reaches a pane as a size.
func TestSetHistoryRoundTrip(t *testing.T) {
	in := wire.Msg{Type: "req", Action: "set-history", History: 2 << 20}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "set-history" || out.History != 2<<20 {
		t.Fatalf("round trip = %q/%d, want set-history/%d", out.Action, out.History, 2<<20)
	}

	b, err := json.Marshal(wire.Msg{Type: "req", Action: "set-history"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["history"]; ok {
		t.Fatalf("unset history kept the key: %s", b)
	}
}

// TestSelectLayoutRoundTrip proves the preset name survives the frame and that
// an unset name leaves the key out.
func TestSelectLayoutRoundTrip(t *testing.T) {
	in := wire.Msg{Type: "req", Action: "select-layout", Layout: "main-vertical"}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "select-layout" || out.Layout != "main-vertical" {
		t.Fatalf("round trip = %q/%q, want select-layout/main-vertical", out.Action, out.Layout)
	}

	b, err := json.Marshal(wire.Msg{Type: "req", Action: "select-layout"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["layout"]; ok {
		t.Fatalf("unset layout kept the key: %s", b)
	}
}

// TestSynchronizeOnRoundTrip proves the optional on field travels true and
// false as real values, and that an absent value leaves the key out so nil
// can toggle.
func TestSynchronizeOnRoundTrip(t *testing.T) {
	for _, v := range []bool{true, false} {
		on := v
		in := wire.Msg{Type: "req", Action: "synchronize-panes", On: &on}
		var buf bytes.Buffer
		if err := wire.WriteMsg(&buf, in); err != nil {
			t.Fatal(err)
		}
		out, err := wire.ReadMsg(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if out.On == nil || *out.On != v {
			t.Fatalf("on %v round trip = %+v, want %v", v, out.On, v)
		}
	}

	b, err := json.Marshal(wire.Msg{Type: "req", Action: "synchronize-panes"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["on"]; ok {
		t.Fatalf("absent on kept the key: %s", b)
	}
}

// TestSnapshotSyncRoundTrip proves the active window's sync flag survives the
// frame when set and stays out of the JSON when off.
func TestSnapshotSyncRoundTrip(t *testing.T) {
	in := wire.Snapshot{Session: "s", Cols: 80, Rows: 24, Sync: true}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, wire.Msg{Type: "snapshot", Snap: &in}); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Snap == nil || !out.Snap.Sync {
		t.Fatalf("sync round trip = %+v, want on", out.Snap)
	}

	b, err := json.Marshal(wire.Snapshot{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("sync")) {
		t.Fatalf("unset sync kept the key: %s", b)
	}
}

// TestWindowInfoLayoutRoundTrip proves the stored preset name survives the
// frame and that an empty name, the custom-tree case, leaves the key out.
func TestWindowInfoLayoutRoundTrip(t *testing.T) {
	in := wire.Snapshot{Session: "s", Windows: []wire.WindowInfo{
		{ID: "w1", Name: "one", Layout: "main-vertical"},
		{ID: "w2", Name: "two"},
	}}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, wire.Msg{Type: "snapshot", Snap: &in}); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Snap == nil || len(out.Snap.Windows) != 2 {
		t.Fatalf("windows round trip = %+v", out.Snap)
	}
	if got := out.Snap.Windows[0].Layout; got != "main-vertical" {
		t.Fatalf("layout round trip = %q, want main-vertical", got)
	}
	if got := out.Snap.Windows[1].Layout; got != "" {
		t.Fatalf("empty layout = %q, want empty", got)
	}

	b, err := json.Marshal(wire.WindowInfo{ID: "w2", Name: "two"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["layout"]; ok {
		t.Fatalf("empty layout kept the key: %s", b)
	}
}

func TestWriteMsgRejectsOversize(t *testing.T) {
	// MaxFrame is the read-side bound; the writer must refuse a payload the
	// peer would drop the connection over.
	m := wire.Msg{Type: "bytes", Data: make([]byte, wire.MaxFrame)}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, m); err == nil {
		t.Fatal("WriteMsg oversize = nil error, want an error naming MaxFrame")
	}
	if buf.Len() != 0 {
		t.Errorf("WriteMsg oversize wrote %d bytes before failing, want none", buf.Len())
	}
}

// TestMsgCarriesNoNonce proves the envelope carries no nonce state: the
// nonce guard came off, and no field may smuggle it back.
func TestMsgCarriesNoNonce(t *testing.T) {
	b, err := json.Marshal(wire.Msg{Type: "req", Action: "toggle-secrets", Target: "w1p1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "nonce") {
		t.Fatalf("envelope carries a nonce field: %s", b)
	}
}

// TestTrustFieldDistinguishesAbsentFromFalse proves the sync verdict is a
// pointer on the wire: absent (the dm exec route) is nil, and false is an
// explicit refusal that must survive the frame.
func TestTrustFieldDistinguishesAbsentFromFalse(t *testing.T) {
	cases := []struct {
		body string
		want *bool
	}{
		{`{"action":"secret-sync","path":"/m"}`, nil},
		{`{"action":"secret-sync","path":"/m","trust":true}`, boolPtr(true)},
		{`{"action":"secret-sync","path":"/m","trust":false}`, boolPtr(false)},
	}
	for _, tc := range cases {
		var m wire.Msg
		if err := json.Unmarshal([]byte(tc.body), &m); err != nil {
			t.Fatalf("%s: %v", tc.body, err)
		}
		switch {
		case tc.want == nil && m.Trust != nil:
			t.Fatalf("%s: trust = %v, want absent", tc.body, *m.Trust)
		case tc.want != nil && (m.Trust == nil || *m.Trust != *tc.want):
			t.Fatalf("%s: trust = %v, want %v", tc.body, m.Trust, *tc.want)
		}
		// The absent verdict stays out of the JSON, so an old peer never
		// reads a decision the sender did not make.
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == nil && strings.Contains(string(b), `"trust"`) {
			t.Fatalf("absent trust kept the key: %s", b)
		}
	}
}

func boolPtr(v bool) *bool { return &v }

// TestSnapshotAskRoundTrip proves the snapshot carries the flattened asks with
// the published field names, and that an empty store leaves the key out.
func TestSnapshotAskRoundTrip(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	in := wire.Snapshot{Session: "s", Ask: []wire.Ask{{
		ID: "a1", Pane: "w1p1", ToolCallID: "toolu_1", At: at,
		Questions: []wire.AskQuestion{{
			Question: "Which base?", Header: "base", MultiSelect: true,
			Options: []wire.AskOption{{Label: "main", Description: "the trunk", Preview: "a diff"}},
		}},
	}}}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, wire.Msg{Type: "snapshot", Snap: &in}); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Snap == nil || len(out.Snap.Ask) != 1 {
		t.Fatalf("ask round trip = %+v, want one ask", out.Snap)
	}
	got := out.Snap.Ask[0]
	if got.ID != "a1" || got.Pane != "w1p1" || got.ToolCallID != "toolu_1" || !got.At.Equal(at) {
		t.Errorf("ask = %+v", got)
	}
	if len(got.Questions) != 1 || !got.Questions[0].MultiSelect ||
		len(got.Questions[0].Options) != 1 || got.Questions[0].Options[0].Preview != "a diff" {
		t.Errorf("questions = %+v", got.Questions)
	}

	b, err := json.Marshal(wire.Snapshot{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"ask"`)) {
		t.Fatalf("an empty store kept the key: %s", b)
	}
}

// TestPasteRoundTrip proves the paste flag survives the frame and that an
// unset flag leaves the key out, so a typed write stays byte-identical on the
// wire to the frames a client sent before the flag existed.
func TestPasteRoundTrip(t *testing.T) {
	in := wire.Msg{Type: "req", Action: "write-to", Target: "w1p1", Msg: "one\ntwo", Paste: true}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "write-to" || out.Msg != "one\ntwo" || !out.Paste {
		t.Fatalf("round trip = %+v, want the paste flag kept", out)
	}
	if out.Enter {
		t.Fatal("a paste round trip grew an enter")
	}

	b, err := json.Marshal(wire.Msg{Type: "req", Action: "write-to", Msg: "ls"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["paste"]; ok {
		t.Fatalf("an unset paste kept the key: %s", b)
	}
}

// TestSnapshotFormRoundTrip proves the snapshot carries the flattened form with
// the published field names and the answer, and that an empty store leaves the
// key out.
func TestSnapshotFormRoundTrip(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	maxLength := 32
	low, high := 1, 9
	step := 2
	in := wire.Snapshot{Session: "s", Form: []wire.Form{{
		ID: "f1", Pane: "w1p1", Title: "Project colour", AskedBy: "pi", At: at,
		Fields: []wire.FormField{
			{
				Name: "project", Kind: "text", Label: "Project", Value: "dm",
				Required: true, MaxLength: &maxLength,
			},
			{
				Name: "mode", Kind: "choice", Value: "solo",
				Options: []wire.FormOption{"solo", "team"},
			},
			{
				Name: "count", Kind: "number", Value: 3,
				Min: &low, Max: &high, Step: &step,
			},
			{Name: "notes", Kind: "note", Text: "Applies to every workspace."},
		},
		Answer: &wire.FormAnswer{At: at, Values: map[string]any{"project": "dm", "count": float64(3)}},
	}}}
	var buf bytes.Buffer
	if err := wire.WriteMsg(&buf, wire.Msg{Type: "snapshot", Snap: &in}); err != nil {
		t.Fatal(err)
	}
	out, err := wire.ReadMsg(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Snap == nil || len(out.Snap.Form) != 1 {
		t.Fatalf("form round trip = %+v, want one form", out.Snap)
	}
	got := out.Snap.Form[0]
	if got.ID != "f1" || got.Pane != "w1p1" || got.Title != "Project colour" ||
		got.AskedBy != "pi" || !got.At.Equal(at) {
		t.Errorf("form = %+v", got)
	}
	if len(got.Fields) != 4 {
		t.Fatalf("fields = %+v, want four", got.Fields)
	}
	if f := got.Fields[0]; f.Value != "dm" || !f.Required || f.MaxLength == nil || *f.MaxLength != 32 {
		t.Errorf("text field = %+v", f)
	}
	if f := got.Fields[1]; len(f.Options) != 2 || f.Options[1] != "team" {
		t.Errorf("choice field = %+v", f)
	}
	if f := got.Fields[2]; f.Value != float64(3) || f.Min == nil || *f.Min != 1 || *f.Step != 2 {
		t.Errorf("number field = %+v", f)
	}
	if f := got.Fields[3]; f.Text != "Applies to every workspace." || f.Value != nil {
		t.Errorf("note field = %+v", f)
	}
	if got.Answer == nil || got.Answer.Values["project"] != "dm" {
		t.Fatalf("answer = %+v", got.Answer)
	}

	b, err := json.Marshal(wire.Snapshot{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"form"`)) {
		t.Fatalf("an empty store kept the key: %s", b)
	}
}

// TestOwnerWire proves a split's owner rides the request, that a shelved pane's
// owner rides both pane shapes the server sends, and that an ownerless request
// and an ownerless pane leave the key out. dm carries the string and reads no
// meaning into it.
func TestOwnerWire(t *testing.T) {
	b, err := json.Marshal(wire.Msg{Type: "req", Action: "split", Shelf: true, Owner: "sin/w1"})
	if err != nil {
		t.Fatal(err)
	}
	var m wire.Msg
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Owner != "sin/w1" || !m.Shelf {
		t.Fatalf("split round trip = %+v, want the owner kept", m)
	}

	b, err = json.Marshal(wire.Msg{Type: "req", Action: "split", Shelf: true})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"owner"`)) {
		t.Fatalf("an ownerless split carries the key: %s", b)
	}

	b, err = json.Marshal(wire.PaneInfo{ID: "w1p1", Shelf: true, Owner: "sin/w1"})
	if err != nil {
		t.Fatal(err)
	}
	var p wire.PaneInfo
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.Owner != "sin/w1" {
		t.Fatalf("pane round trip = %+v, want the owner kept", p)
	}

	b, err = json.Marshal(wire.AllPane{ID: "w1p1", Shelf: true, Owner: "sin/w1"})
	if err != nil {
		t.Fatal(err)
	}
	var ap wire.AllPane
	if err := json.Unmarshal(b, &ap); err != nil {
		t.Fatal(err)
	}
	if ap.Owner != "sin/w1" {
		t.Fatalf("all-pane round trip = %+v, want the owner kept", ap)
	}
}

// TestChunkStampRoundTrip proves a stamped bytes frame carries every stage that
// rides the wire back out unchanged, so a rig reads what the pane wrote rather
// than a zero it cannot tell from a fast stage.
func TestChunkStampRoundTrip(t *testing.T) {
	st := &wire.ChunkStamp{Seq: 42, Produced: 1000, Enqueued: 1200}
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 42, Data: []byte("hi"), Stamp: st}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got wire.Msg
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Stamp == nil {
		t.Fatalf("the stamp was dropped: %s", b)
	}
	if *got.Stamp != *st {
		t.Fatalf("stamp round trip = %+v, want %+v", *got.Stamp, *st)
	}
	if !got.Stamp.Takes() {
		t.Fatalf("the round-tripped stamp does not read as whole: %+v", *got.Stamp)
	}
}

// TestUnstampedBytesFrameIsUnchanged pins the off path against a literal. A
// bytes frame nobody asked to have stamped must marshal to exactly these bytes:
// the hot path is every frame of every session, so a key that appears when the
// opt-in is off is a regression in the shape of the whole stream, not a
// cosmetic difference. The literal is written out on purpose. Comparing against
// a marshal of the same struct would pass whatever the struct did.
func TestUnstampedBytesFrameIsUnchanged(t *testing.T) {
	m := wire.Msg{Type: "bytes", Target: "w1p1", Seq: 7, Data: []byte("abc")}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"bytes","target":"w1p1","data":"YWJj","seq":7}`
	if string(b) != want {
		t.Fatalf("unstamped bytes frame = %s,\nwant %s", b, want)
	}
	if bytes.Contains(b, []byte("stamp")) {
		t.Fatalf("the off path still carries a stamp key: %s", b)
	}
}

// TestChunkStampTakesRefusesAZeroStage proves a stage the pipeline has not
// reached reads as missing rather than instantaneous: subtracting a zero
// Enqueued from Produced would report a negative, and a reader that swallowed
// it would print a stage that ran before its own cause.
func TestChunkStampTakesRefusesAZeroStage(t *testing.T) {
	cases := []struct {
		name  string
		st    *wire.ChunkStamp
		takes bool
	}{
		{"nil", nil, false},
		{"produced only", &wire.ChunkStamp{Produced: 10}, false},
		{"enqueued before produced", &wire.ChunkStamp{Produced: 10, Enqueued: 5}, false},
		{"whole", &wire.ChunkStamp{Produced: 10, Enqueued: 10}, true},
		{"zero produced", &wire.ChunkStamp{Enqueued: 10}, false},
	}
	for _, tc := range cases {
		if got := tc.st.Takes(); got != tc.takes {
			t.Errorf("%s: Takes = %v, want %v", tc.name, got, tc.takes)
		}
	}
}

// TestKindRoundTrip proves the optional kind a pane reports on OSC 7501 rides
// the wire on all three shapes that carry it: the status, the pane info and the
// all-pane row. An empty kind leaves the key out, so a pane that never reported
// one sends the frame it always did.
func TestKindRoundTrip(t *testing.T) {
	b, err := json.Marshal(wire.Status{State: "working", Kind: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"kind":"gate"`)) {
		t.Fatalf("status %s carries no kind", b)
	}
	var st wire.Status
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "working" || st.Kind != "gate" {
		t.Fatalf("status read back as %+v", st)
	}
	for _, m := range []any{
		wire.PaneInfo{ID: "w1p1", Kind: "gate"},
		wire.AllPane{ID: "w1p1", Kind: "gate"},
	} {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got.Kind != "gate" {
			t.Fatalf("%T round trip = %s", m, b)
		}
	}
	for _, m := range []any{
		wire.Status{State: "working"},
		wire.PaneInfo{ID: "w1p1"},
		wire.AllPane{ID: "w1p1"},
	} {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("kind")) {
			t.Fatalf("%T grew a kind key: %s", m, b)
		}
	}
}

// TestShelfBottomIsClientOnly proves the shelf placement is a client switch:
// it never rides the wire in either direction, so the server cannot pin the
// shelf on a client that never asked for it.
func TestShelfBottomIsClientOnly(t *testing.T) {
	b, err := json.Marshal(wire.Snapshot{Session: "s", ShelfBottom: true})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("shelfBottom")) {
		t.Fatalf("the client switch reached the wire: %s", b)
	}
	var back wire.Snapshot
	if err := json.Unmarshal([]byte(`{"session":"s","shelfBottom":true}`), &back); err != nil {
		t.Fatal(err)
	}
	if back.ShelfBottom {
		t.Fatal("a shelfBottom key on the wire set the client switch")
	}
}
