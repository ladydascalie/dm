package sinview

// How much of a resumed frame is the transcript render? The benchmark builds a
// session the size of a long conversation and times one cold frame at a pane
// width, with the rows cache invalidated each time.

import (
	"fmt"
	"strings"
	"testing"

	"dm/internal/sin"
)

// benchRecords is a conversation the size of a busy day: answers with markdown,
// tool calls and their results, one small block each.
func benchRecords(turns int) []sin.Record {
	recs := make([]sin.Record, 0, turns*4)
	for i := 0; i < turns; i++ {
		id := fmt.Sprintf("c%d", i)
		recs = append(recs,
			userRecord(fmt.Sprintf("turn %d: look at the thing", i)),
			assistantRecord(strings.Repeat("Some **markdown** prose with a [link](https://example.test) and `code`.\n\n", 20)+
				"- a bullet\n- another bullet\n", call(id, "bash", `{"command":"rg -n foo internal"}`)),
			toolResult(id, "bash", strings.Repeat("internal/x.go:12:foo bar\n", 200)),
		)
	}
	return recs
}

func BenchmarkTranscript(b *testing.B) {
	for _, turns := range []int{50, 150, 300} {
		b.Run(fmt.Sprintf("%dturns", turns), func(b *testing.B) {
			log := fakeLog(b, "main", benchRecords(turns)...)
			m := newModel("main")
			m.log = log
			m.cols, m.rows = 150, 60
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m.cacheKey = rowsKey{}
				m.transcript(150)
			}
		})
	}
}
