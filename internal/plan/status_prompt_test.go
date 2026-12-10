package plan

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const promptPendingPlan = `encounter: pp
minions:
  - {id: w1, role: worker, worktree: w1}
units:
  - id: A
    minion: w1
    paths: [a/**]
    goal: first
`

// promptSnapshot is one working unit whose prompt is pending or confirmed.
func promptSnapshot(t *testing.T, pending bool) Snapshot {
	t.Helper()
	p := decodeOK(t, promptPendingPlan)
	st := plannedState(t, p)
	if err := st.SetUnit("A", "working", ""); err != nil {
		t.Fatal(err)
	}
	st.SetPromptPending("A", pending)
	return BuildSnapshot(p, "plan.yaml", *st, nil)
}

// unitLine is the one table row that names the unit's goal.
func unitLine(t *testing.T, s Snapshot) string {
	t.Helper()
	var buf bytes.Buffer
	RenderText(&buf, s)
	var rows []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "deps 0/0: first") {
			rows = append(rows, line)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows for A, want 1:\n%s", len(rows), buf.String())
	}
	return rows[0]
}

// The mark is the only difference between the two rows: a confirmed prompt
// prints exactly the row it printed before the mark existed, and an
// unconfirmed one carries the words that name it.
func TestStatusTextPromptPendingMark(t *testing.T) {
	confirmed := unitLine(t, promptSnapshot(t, false))
	pending := unitLine(t, promptSnapshot(t, true))

	if strings.Contains(confirmed, PromptPendingMark) {
		t.Fatalf("a confirmed prompt carries the mark: %q", confirmed)
	}
	if got, want := confirmed, "  A     w1    -               working  deps 0/0: first"; got != want {
		t.Fatalf("confirmed row\n got %q\nwant %q", got, want)
	}
	if got, want := pending, "  A     w1    -               working  prompt unconfirmed  deps 0/0: first"; got != want {
		t.Fatalf("pending row\n got %q\nwant %q", got, want)
	}
}

// The mark says nothing about the unit's status: it does not settle it, move
// it between sections or change its word.
func TestStatusPromptPendingKeepsStatus(t *testing.T) {
	s := promptSnapshot(t, true)
	if len(s.Units) != 1 {
		t.Fatalf("got %d unit rows, want 1", len(s.Units))
	}
	u := s.Units[0]
	if u.Status != "working" {
		t.Fatalf("status %q, want working", u.Status)
	}
	if !u.PromptPending {
		t.Fatal("the row did not read the pending flag")
	}
	if s.Counts["working"] != 1 {
		t.Fatalf("counts %v: the unit left its section", s.Counts)
	}
}

// dm plan status JSON carries the field, and omits it for a confirmed prompt.
func TestStatusJSONCarriesPromptPending(t *testing.T) {
	var got struct {
		Units []struct {
			ID            string `json:"id"`
			PromptPending bool   `json:"prompt_pending"`
		} `json:"units"`
	}
	raw, err := json.Marshal(promptSnapshot(t, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Units) != 1 || got.Units[0].ID != "A" {
		t.Fatalf("units %+v", got.Units)
	}
	if !got.Units[0].PromptPending {
		t.Fatalf("prompt_pending did not survive the JSON round trip: %s", raw)
	}

	confirmed, err := json.Marshal(promptSnapshot(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(confirmed), "prompt_pending") {
		t.Fatalf("a confirmed prompt writes the field: %s", confirmed)
	}
}
