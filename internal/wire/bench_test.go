package wire_test

// The base64 tax on the output stream: every byte a pane produces rides
// Msg.Data, and Msg.Data is a []byte field, so JSON carries it as base64. These
// two benchmarks price one frame of 32 KiB, which is one read of a pane's PTY.
//
// The marshal writes into a buffer it grew once, so the 4/3 shows up as the
// frame's size rather than as a fresh allocation per iteration.

import (
	"bytes"
	"encoding/json"
	"testing"

	"dm/internal/wire"
)

// benchPayload is 32 KiB of what a pty actually produces: printable ASCII with
// CRLF line ends. It is base64 heavy and JSON escape free, so the size the
// benchmark reports is the base64 inflation alone.
func benchPayload() []byte {
	const line = "building dm/internal/server: ok\r\n"
	data := make([]byte, 0, 32<<10)
	for len(data) < 32<<10 {
		data = append(data, line...)
	}
	return data[:32<<10]
}

// benchMsg is the envelope a bytes frame carries: 32 KiB of output in Data.
func benchMsg() wire.Msg {
	return wire.Msg{Type: "bytes", Target: "w1p1", Seq: 1, Data: benchPayload()}
}

// benchFrame keeps the marshal and unmarshal results live so the compiler
// cannot drop the work.
var (
	benchFrame []byte
	benchMsg2  wire.Msg
)

// BenchmarkMsgMarshal prices the encode side: one Msg with 32 KiB of Data as
// JSON. SetBytes makes the MB/s a payload rate, and wire-B/op reports the frame
// the socket actually writes, so the 4/3 is in the number.
func BenchmarkMsgMarshal(b *testing.B) {
	m := benchMsg()
	// A buffer grown once: the encode itself must not pay for the allocation
	// that would hide the frame size.
	var buf bytes.Buffer
	buf.Grow(len(m.Data)*4/3 + 512)
	enc := json.NewEncoder(&buf)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := enc.Encode(m); err != nil {
			b.Fatalf("encode: %v", err)
		}
	}
	b.StopTimer()
	benchFrame = buf.Bytes()
	// Encode appends one newline past the JSON object; the socket writes the
	// object.
	b.ReportMetric(float64(buf.Len()-1), "wire-B/op")
	b.SetBytes(int64(len(m.Data)))
}

// BenchmarkMsgUnmarshal prices the decode side, which is what the server pays
// for every frame a pane sends it. The decoder allocates the 32 KiB Data slice
// every time: that allocation is the frame, not an overhead.
func BenchmarkMsgUnmarshal(b *testing.B) {
	m := benchMsg()
	frame, err := json.Marshal(m)
	if err != nil {
		b.Fatalf("marshal: %v", err)
	}
	out := wire.Msg{}
	b.SetBytes(int64(len(m.Data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out = wire.Msg{}
		if err := json.Unmarshal(frame, &out); err != nil {
			b.Fatalf("unmarshal: %v", err)
		}
	}
	benchMsg2 = out
	b.ReportMetric(float64(len(frame)), "wire-B/op")
}

// TestBenchFixtureShape guards the fixture the two benchmarks price: 32 KiB in,
// a frame a third larger on the wire, and a round trip that returns the bytes.
func TestBenchFixtureShape(t *testing.T) {
	m := benchMsg()
	if len(m.Data) != 32<<10 {
		t.Fatalf("payload is %d bytes, want 32 KiB", len(m.Data))
	}
	frame, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	ratio := float64(len(frame)) / float64(len(m.Data))
	if ratio < 1.3 || ratio > 1.45 {
		t.Fatalf("frame is %d bytes for %d of payload, a %.2f ratio, want the base64 4/3",
			len(frame), len(m.Data), ratio)
	}
	var back wire.Msg
	if err := json.Unmarshal(frame, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !bytes.Equal(back.Data, m.Data) {
		t.Fatalf("round trip returned %d bytes, want the %d it started with",
			len(back.Data), len(m.Data))
	}
	t.Logf("%d bytes of payload ride a %d byte frame (%.3f)", len(m.Data), len(frame), ratio)
}
