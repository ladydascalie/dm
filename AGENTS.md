# dm repository rules

Rules for a session working in this checkout. The global rules live in
`~/.agents/AGENTS.md`.

## Signalling

Never call `syscall.Kill` or `unix.Kill` directly. Use `dm/internal/pidsig`:
`pidsig.Signal` for one process, `pidsig.SignalGroup` for a process group, and
`pidsig.Alive` to ask whether a pid names a live process.

A pid is untrusted input. `kill(-1, sig)` signals every process the caller may
signal, which for this user is the whole desktop session.

Never read `.Pid` off an `*os.Process` that a `Release` may have touched.
`os.Process.Release` sets `Pid` to `-1`, so a later kill on it is `kill(-1, sig)`.
Capture the pid at `Start` time.

`TestNoRawKillCall` (`internal/pidsig/rawkill_test.go`) is the gate. It fails on
any raw kill call outside `internal/pidsig`.
