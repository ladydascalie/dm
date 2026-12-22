//go:build js

package sin

// The store's lock on wasm: a no-op. A browser tab has no flock and is the only
// writer, so the claim exists to keep the shared callers compiling.

// mcpAuthLock is the exclusive claim on the credential store. On wasm there is
// no second process to contend with.
type mcpAuthLock struct{}

// lockMCPAuth returns at once: a tab never contends for the store.
func lockMCPAuth() (*mcpAuthLock, error) { return &mcpAuthLock{}, nil }

// release has nothing to drop.
func (l *mcpAuthLock) release() {}
