package sinview

import (
	"fmt"
	"strings"
	"testing"

	"dm/internal/sin"
)

// cachedLog is billedLog with the provider's cache count on the one usage
// record, so the bill has a hit rate to print. The fixture is the accepted v6
// read: 23k of prompt at 71 percent cached, sixteen mills, twenty eight rounds.
func cachedLog(t *testing.T, prompt, cached int, cost float64, rounds int) *sin.Session {
	t.Helper()
	recs := []sin.Record{userRecord("go")}
	for i := range rounds {
		recs = append(recs, sin.Record{Kind: "msg", Msg: &sin.Message{
			Role:      "assistant",
			ToolCalls: []sin.ToolCall{{ID: fmt.Sprint(i), Function: sin.FunctionCall{Name: "read", Arguments: "{}"}}},
		}})
	}
	recs = append(recs, sin.Record{
		Kind:  "usage",
		Model: "test/model",
		Usage: &sin.Usage{PromptTokens: prompt, CompletionTokens: 200, Cost: cost, CachedTokens: cached},
		Chars: &sin.ReqChars{},
	})
	return fakeLog(t, "main", recs...)
}

// TestHeaderCarriesTheCacheRateOnAWidePane pins the accepted v6 read at 100
// columns: the bill carries the hit rate beside the context figure, and the
// whole row fits, so nothing is folded and no mark stands on it.
func TestHeaderCarriesTheCacheRateOnAWidePane(t *testing.T) {
	m := modelFor(t, cachedLog(t, 23000, 16330, 0.01609, 28), 100, 20)
	m.window = 1000000
	m.workspace = "/home/b/Code/Personal/dm"

	bill := m.meter()
	if !strings.Contains(bill, "(71% cached)") {
		t.Fatalf("bill = %q, want the cache rate beside the context figure", bill)
	}
	if !strings.HasPrefix(bill, "23k ctx (71% cached) · $0.01609") {
		t.Fatalf("bill = %q, want the rate inside the head, before the cost", bill)
	}

	row := plainRow(m.headerRow(m.layoutOf()))
	if !strings.Contains(row, "(71% cached)") {
		t.Fatalf("header = %q, want the cache rate painted", row)
	}
	if strings.Contains(row, "…") {
		t.Fatalf("header = %q, want no fold at 100 columns", row)
	}
}

// TestHeaderDropsTheCacheClauseBeforeTheCost pins where the cache clause sits in
// the fold: it is its own field, so a folded bill drops it before the cost it
// could not have been computed without. A row that lost the clause still names
// the price, and never paints a fragment of the clause.
//
// The brief asked for this at 60 columns. It cannot happen there: the v6 bill is
// 44 cells without the turn segment, so at 60 it fits whole and the turn segment
// is what folds instead. The clause gives way in the band where the bill no
// longer fits: 46 through 52 columns. The test reads both widths, so the claim
// is the code's behaviour and not the brief's arithmetic.
func TestHeaderDropsTheCacheClauseBeforeTheCost(t *testing.T) {
	// Every width: a row that carries the clause carries a whole one, and it
	// rides the context figure it measured.
	for cols := 8; cols <= 100; cols++ {
		m := modelFor(t, cachedLog(t, 23000, 16330, 0.01609, 28), cols, 20)
		m.window = 1000000
		m.workspace = "/home/b/Code/Personal/dm"
		row := plainRow(m.headerRow(m.layoutOf()))

		if !strings.Contains(row, "cached") {
			continue
		}
		if !strings.Contains(row, "% cached)") {
			t.Fatalf("%d cols: the cache clause is cut: %q", cols, row)
		}
		if strings.Count(row, "(") != strings.Count(row, ")") {
			t.Fatalf("%d cols: the cache clause lost a bracket: %q", cols, row)
		}
		idx := strings.Index(row, "% cached)")
		if !strings.Contains(row[:idx], "ctx") {
			t.Fatalf("%d cols: the cache clause stands without its context figure: %q", cols, row)
		}
	}

	// 48 columns is the fold that matters: the bill no longer fits, so the
	// clause goes and the cost stays. It is the head's first field, so it is
	// the first thing a narrow pane can spare.
	m := modelFor(t, cachedLog(t, 23000, 16330, 0.01609, 28), 48, 20)
	m.window = 1000000
	m.workspace = "/home/b/Code/Personal/dm"
	row := plainRow(m.headerRow(m.layoutOf()))
	if strings.Contains(row, "cached") {
		t.Fatalf("the 48 column header = %q, want the cache clause dropped", row)
	}
	if !strings.Contains(row, "$0.01609") {
		t.Fatalf("the 48 column header = %q, want the cost kept", row)
	}
	if !strings.Contains(row, "of 1M") {
		t.Fatalf("the 48 column header = %q, want the window share kept", row)
	}

	// 60 columns keeps the clause, because the bill fits once the turn segment
	// folds away. This is the width the brief named, so it is pinned.
	wide := modelFor(t, cachedLog(t, 23000, 16330, 0.01609, 28), 60, 20)
	wide.window = 1000000
	wide.workspace = "/home/b/Code/Personal/dm"
	row = plainRow(wide.headerRow(wide.layoutOf()))
	if !strings.Contains(row, "(71% cached)") {
		t.Fatalf("the 60 column header = %q, want the cache clause kept", row)
	}
	if strings.Contains(row, "turn ") {
		t.Fatalf("the 60 column header = %q, want the turn segment dropped first", row)
	}
}

// TestHeaderWithoutCachedTokensReadsAsBefore pins the untouched case: a session
// that cached nothing paints no clause and no empty brackets, so the bill is
// the string it was before the cache rate existed.
func TestHeaderWithoutCachedTokensReadsAsBefore(t *testing.T) {
	m := modelFor(t, billedLog(t, 12000, 10, 0.42), 100, 20)
	m.window = 1048576
	m.workspace = "/home/b/Code/Personal/dm"
	if bill := m.meter(); strings.Contains(bill, "cached") || strings.Contains(bill, "(") {
		t.Fatalf("bill = %q, want no cache clause", bill)
	}
	if got := billHead(m.meter()); got != "12k ctx" {
		t.Fatalf("the head is %q, want the plain context figure", got)
	}
}

// billHead is the bill's first field, up to the first separator. The test reads
// it to prove the head's shape without pinning the rest of the row.
func billHead(bill string) string {
	head, _, _ := strings.Cut(bill, " · ")
	return head
}
