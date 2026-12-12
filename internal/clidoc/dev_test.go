package clidoc

import (
	"strings"
	"testing"
)

// devRowNames are the rows the dev group carries, in table order.
var devRowNames = []string{"dev", "dev up", "dev down", "dev tasks", "dev ls", "dev fleet", "dev port", "dev rm"}

// TestDevRowsCarryTheGroup proves every dev row sits in the dev group, and the
// group sits after observe in cliGroups: the table renders it there.
func TestDevRowsCarryTheGroup(t *testing.T) {
	for _, name := range devRowNames {
		c, ok := verbRow(name)
		if !ok {
			t.Errorf("no row for %q", name)
			continue
		}
		if c.group != groupDev {
			t.Errorf("row %q carries group %q, want %q", name, c.group, groupDev)
		}
	}
	pos := map[string]int{}
	for i, g := range cliGroups {
		pos[g.id] = i
	}
	dev, ok := pos[groupDev]
	if !ok {
		t.Fatal("cliGroups carries no dev group")
	}
	if observe, ok := pos[groupObserve]; !ok || dev != observe+1 {
		t.Errorf("dev group sits at %d, want right after observe (%d)", dev, observe)
	}
}

// TestDevSubcommandsNamesEveryVerb proves the bare dm dev help lists the three
// subverbs and nothing else, the way MsgSubcommands does.
func TestDevSubcommandsNamesEveryVerb(t *testing.T) {
	text := DevSubcommands()
	for _, want := range []string{"dm dev tasks", "dm dev up", "dm dev down", "dm dev ls", "dm dev fleet", "dm dev port", "dm dev rm", "dm dev <verb> -h"} {
		if !strings.Contains(text, want) {
			t.Errorf("DevSubcommands does not carry %q", want)
		}
	}
	for _, no := range []string{"dm dev --json", "dm msg"} {
		if strings.Contains(text, no) {
			t.Errorf("DevSubcommands carries %q", no)
		}
	}
}

// TestDevRowCarriesTheCommandShape proves the bare row takes the command and
// its arguments, and each subverb declares the flags its verb reads.
func TestDevRowCarriesTheCommandShape(t *testing.T) {
	c, ok := verbRow("dev")
	if !ok {
		t.Fatal("no row for dev")
	}
	if c.args != "<command> [args...]" {
		t.Errorf("dev args = %q, want <command> [args...]", c.args)
	}
	want := map[string][]string{
		"dev":       {"shelf", "group", "owner", "task"},
		"dev up":    {"json", "no-wait"},
		"dev down":  {},
		"dev tasks": {"json"},
		"dev ls":    {"json", "live"},
		"dev fleet": {"s", "interval", "once"},
		"dev port":  {"json", "check"},
		"dev rm":    {"stale"},
	}
	for name, flags := range want {
		got := map[string]bool{}
		for _, f := range VerbFlags(name) {
			got[f.Name] = true
		}
		for _, f := range flags {
			if !got[f] {
				t.Errorf("dm %s does not declare --%s", name, f)
			}
		}
	}
}
