package cli

// The --timebox door: a Go duration the harness line carries to the model,
// absent by default. Zero, the absent flag, is no timebox.

import (
	"testing"
	"time"
)

// TestTimeboxFlagParses proves --timebox takes a Go duration and leaves the
// field zero when the flag is absent.
func TestTimeboxFlagParses(t *testing.T) {
	c := newFlagsAt(t.TempDir(), "sin")
	if err := c.parse([]string{"--timebox", "20m"}); err != nil {
		t.Fatalf("--timebox 20m: %v", err)
	}
	if c.timebox != 20*time.Minute {
		t.Fatalf("timebox = %v, want 20m", c.timebox)
	}

	c = newFlagsAt(t.TempDir(), "sin")
	if err := c.parse([]string{"--timebox", "1h30m"}); err != nil {
		t.Fatalf("--timebox 1h30m: %v", err)
	}
	if c.timebox != 90*time.Minute {
		t.Fatalf("timebox = %v, want 1h30m", c.timebox)
	}

	// The absent flag is no timebox, not a number nobody typed.
	c = newFlagsAt(t.TempDir(), "sin")
	if err := c.parse(nil); err != nil {
		t.Fatalf("a bare parse: %v", err)
	}
	if c.timebox != 0 {
		t.Fatalf("an absent --timebox set %v, want zero", c.timebox)
	}
}

// TestTimeboxFlagRefusesBadValues proves the flag refuses what is not a
// duration and what is negative, the way --rounds refuses zero.
func TestTimeboxFlagRefusesBadValues(t *testing.T) {
	for _, bad := range []string{"wide", "-5m", "20", "1h30", "500ms", "999ms", "1ms"} {
		t.Run(bad, func(t *testing.T) {
			var d time.Duration
			err := (timeboxValue{&d}).Set(bad)
			if err == nil {
				t.Fatalf("--timebox %s was accepted", bad)
			}
			if d != 0 {
				t.Fatalf("--timebox %s set %v, want the flag left absent", bad, d)
			}
		})
	}
}
