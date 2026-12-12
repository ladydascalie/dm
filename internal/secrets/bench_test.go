package secrets

// The pane's scrub stage calls RedactInto for every chunk it publishes and
// HoldBack for the tail of that chunk, and both loop over every needle in the
// list. This is the gap the performance draft missed: the redaction a pane
// actually runs lives here, and here had no benchmark.
//
// The question the two benchmarks answer is whether the cost curve is flat in
// the needle count or linear in it. The haystack is the same 32 KiB in every
// sub-benchmark and holds one occurrence, so the match work is constant and the
// only variable is how many values the scan walks.

import (
	"bytes"
	"testing"
)

// benchNeedle is one value's shape: long enough to clear MinRedactLen, short
// enough that a list of fifty is bound by the count and not by the bytes.
func benchNeedle(i int) string {
	return "s3cr3t-value-" + two(i)
}

// two renders i below 100 as two digits, so every needle is the same length and
// the longest-needle bound does not move with the list size.
func two(i int) string {
	if i < 10 {
		return "0" + string(rune('0'+i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// benchHaystack is 32 KiB of ordinary output with one needle in it, the shape a
// chunk takes when a program prints a secret once and a megabyte of prose.
func benchHaystack() []byte {
	needle := benchNeedle(0)
	out := make([]byte, 0, 32<<10)
	line := []byte("ok  \tdm/internal/server\t0.412s\r\n")
	// Room is kept for the needle, so filling the chunk cannot truncate it.
	for len(out)+len(line)+len(needle) <= 32<<10 {
		out = append(out, line...)
	}
	out = append(out, needle...)
	for len(out) < 32<<10 {
		out = append(out, '\r', '\n')
	}
	return out[:32<<10]
}

// benchNeedles builds a list of k values, listed so the longest is found last.
func benchNeedles(k int) [][]byte {
	values := make([]string, k)
	for i := range values {
		values[i] = benchNeedle(i)
	}
	return Needles(values)
}

// benchOut is the sink the redacted bytes land in. A buffer grown once keeps
// the measurement on the scan rather than on the growth.
var benchOut bytes.Buffer

// BenchmarkRedactInto prices one 32 KiB chunk through the leftmost-longest
// scan, the way scrubber.feed calls it: not final, because a next chunk can
// still complete a match that straddles the boundary.
func BenchmarkRedactInto(b *testing.B) {
	data := benchHaystack()
	for _, k := range []int{0, 1, 10, 50} {
		b.Run(itoa(k, "needles"), func(b *testing.B) {
			needles := benchNeedles(k)
			if k > 0 && HoldBack(needles, Longest(needles), data) != 0 {
				b.Fatalf("the haystack ends inside a needle, so the hold-back is not zero")
			}
			benchOut.Grow(len(data) * 2)
			b.SetBytes(int64(len(data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchOut.Reset()
				pos := RedactInto(&benchOut, needles, data, false)
				benchOut.Write(data[pos:])
			}
		})
	}
}

// BenchmarkHoldBack prices the tail scan that follows every RedactInto in a
// streaming caller. The haystack ends on a line break, so this is the worst
// case: no suffix can begin a match, and the loop walks every suffix length
// against every needle before it answers zero.
func BenchmarkHoldBack(b *testing.B) {
	data := benchHaystack()
	// The tail is the part a feed actually hands to HoldBack: the bytes after
	// the last finalised match.
	tail := data[len(data)-(MaxRedactLen-1):]
	for _, k := range []int{0, 1, 10, 50} {
		b.Run(itoa(k, "needles"), func(b *testing.B) {
			needles := benchNeedles(k)
			maxLen := Longest(needles)
			b.SetBytes(int64(len(tail)))
			b.ResetTimer()
			held := 0
			for i := 0; i < b.N; i++ {
				held = HoldBack(needles, maxLen, tail)
			}
			if held != 0 {
				b.Fatalf("held %d bytes of ordinary text back", held)
			}
		})
	}
}

// itoa is the sub-benchmark name for a needle count: "0needles", "50needles".
func itoa(k int, unit string) string {
	if k == 0 {
		return "0" + unit
	}
	digits := ""
	for n := k; n > 0; n /= 10 {
		digits = string(rune('0'+n%10)) + digits
	}
	return digits + unit
}

// TestBenchFixtures pins what the two benchmarks assume: the haystack is one
// chunk, it holds exactly one needle occurrence, and the tail hold-back is zero.
func TestBenchFixtures(t *testing.T) {
	data := benchHaystack()
	if len(data) != 32<<10 {
		t.Fatalf("haystack is %d bytes, want 32 KiB", len(data))
	}
	needles := benchNeedles(50)
	if len(needles) != 50 {
		t.Fatalf("50 values became %d needles", len(needles))
	}
	if got := bytes.Count(data, []byte(benchNeedle(0))); got != 1 {
		t.Fatalf("the haystack holds %d occurrences of one value, want 1", got)
	}
	for _, n := range needles {
		if bytes.Count(data, n) > 1 {
			t.Fatalf("%q appears more than once, so the match work moves with the list", n)
		}
	}
	var out bytes.Buffer
	pos := RedactInto(&out, needles, data, false)
	out.Write(data[pos:])
	if len(out.Bytes()) != len(data) {
		t.Fatalf("redaction changed the length from %d to %d", len(data), out.Len())
	}
	if !bytes.Equal(out.Bytes(), bytes.ReplaceAll(data, []byte(benchNeedle(0)),
		bytes.Repeat([]byte{RedactByte}, len(benchNeedle(0))))) {
		t.Fatal("the redacted chunk is not the haystack with the one value replaced")
	}
}
