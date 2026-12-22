//go:build js

package testutil

import (
	"errors"
	"os"
)

// tryLock has no meaning in a browser tab: the wasm build has no second suite
// run to lock against. The refusal is explicit rather than a silent no-op.
func tryLock(*os.File) (bool, error) {
	return false, errors.New("the suite lock is not supported on this platform")
}
