package session

import (
	"os"
	"strings"
	"testing"

	"dm/internal/paths"
)

// TestOwnerRoundTrip proves a pane's owner survives a save and a reload, and
// that a state with no owner writes no key for one: dm stores the string and
// never reads a meaning into it.
func TestOwnerRoundTrip(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	st := NewStateAt(root, "owned")
	st.Panes["w1p1"] = &PaneState{Owner: "sin/w1", Group: "sin"}
	st.Shelf = []string{"w1p1"}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := LoadStateAt(root, "owned")
	if err != nil {
		t.Fatal(err)
	}
	if o := got.Panes["w1p1"].Owner; o != "sin/w1" {
		t.Fatalf("pane owner = %q, want sin/w1", o)
	}

	// A pane with no owner leaves the key out of the file.
	plain := NewStateAt(root, "unowned")
	plain.Panes["w1p1"] = &PaneState{Group: "sin"}
	if err := plain.Save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(plain.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"owner"`) {
		t.Fatalf("an unowned pane writes the key: %s", b)
	}
}

// TestOwnerAbsentInOldState proves a state file written before the owner field
// existed loads, with the pane's owner empty and the rest of the pane intact.
func TestOwnerAbsentInOldState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const raw = `{
  "name": "oldowner",
  "workspaces": [
    {"id": "s1", "name": "main",
     "windows": [{"id": "w1", "name": "one", "root": {"pane": "w1p1"}, "focus": "w1p1"}],
     "active": 0}
  ],
  "active": 0,
  "cols": 80,
  "rows": 24,
  "panes": {"w1p1": {"cols": 20, "rows": 10, "group": "sin"}},
  "shelf": ["w1p1"],
  "nextWorkspace": 1,
  "nextWindow": 1,
  "idVersion": 2
}`
	if err := os.MkdirAll(paths.SessionDirAt(root, "oldowner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.StatePathAt(root, "oldowner"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := LoadStateAt(root, "oldowner")
	if err != nil {
		t.Fatal(err)
	}
	ps := old.Panes["w1p1"]
	if ps == nil {
		t.Fatal("the old state lost its pane")
	}
	if o := ps.Owner; o != "" {
		t.Fatalf("owner from an old state file = %q, want empty", o)
	}
	if g := ps.Group; g != "sin" {
		t.Fatalf("group from an old state file = %q, want sin", g)
	}
}
