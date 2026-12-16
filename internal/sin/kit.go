package sin

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The five wrapper tools ship inside the binary. Each one is a shell script
// whose --describe JSON is its schema and whose body calls an external CLI (mem,
// dm plan, ved), so the wrapper is the contract: copied byte for byte, never
// reimplemented in Go. Embedding them means parking the sin repo does not
// delete the tool set.
//
//go:embed tools/sin-tool-*
var kit embed.FS

// kitDir is where the embedded set lives inside the FS.
const kitDir = "tools"

// InstallKit materializes the embedded wrappers into dir as executable files.
// dir is regenerable state, never the operator's config directory: the shipped
// copy lands under <cfg.State>/tools, so dm's config directory is untouched.
//
// A file is rewritten only when its content differs, so a second build writes
// nothing and the caller's mtimes stay put.
func InstallKit(dir string) error {
	if dir == "" {
		return fmt.Errorf("kit: no install directory")
	}
	entries, err := fs.ReadDir(kit, kitDir)
	if err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("kit: %w", err)
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		want, err := fs.ReadFile(kit, kitDir+"/"+e.Name())
		if err != nil {
			return fmt.Errorf("kit: %w", err)
		}
		path := filepath.Join(dir, e.Name())
		if have, err := os.ReadFile(path); err == nil && string(have) == string(want) {
			// Same bytes: keep the file, and its mtime, as they are.
			if err := ensureExecutable(path); err != nil {
				return err
			}
			continue
		}
		if err := os.WriteFile(path, want, 0o755); err != nil {
			return fmt.Errorf("kit: %w", err)
		}
		// WriteFile keeps the mode of an existing file, so a stale 0644 copy
		// would stay unrunnable. Discovery skips a tool without the execute bit.
		if err := ensureExecutable(path); err != nil {
			return err
		}
	}
	return nil
}

// ensureExecutable adds the execute bits when a file lacks them, without
// rewriting its content.
func ensureExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	if info.Mode()&0o111 == 0o111 {
		return nil
	}
	if err := os.Chmod(path, info.Mode().Perm()|0o111); err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	return nil
}
