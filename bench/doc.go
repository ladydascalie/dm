// Package bench is the soak rig: one server, N panes, M synthetic wire
// clients and a rate-limited producer, with one JSONL sample per second.
//
// The rig separates the server's fan-out from a client's render. Its clients
// attach over the wire, decode every frame and never draw, so a number here is
// the server's cost and the socket's, not a terminal's. A scenario is a value,
// not a hardcoded run: the panes, the clients, the bytes per second and the
// duration are fields, so an experiment varies them without touching this
// code.
//
// The rig is opt-in, the way internal/esctest is opt-in. A test that runs it
// skips unless DM_BENCH is set, so `go test ./...` stays green on a machine
// that has no patience for a ten second soak.
package bench

import "os"

// EnvGate is the variable that turns the rig on. Any non-empty value enables
// it; the brief and the accept command use DM_BENCH=1.
const EnvGate = "DM_BENCH"

// Enabled reports whether the rig may run in this process.
func Enabled() bool { return os.Getenv(EnvGate) != "" }
