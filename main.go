package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dm/internal/cli"
	"dm/internal/clidoc"
	"dm/internal/client"
	"dm/internal/pane"
	"dm/internal/server"
	"dm/internal/version"
)

func main() {
	args := os.Args[1:]
	if invokedAsPlan() {
		// The old binary name: the whole run is the plan group, so
		// `dungeon up` and `dm plan up` are one path through one case. A
		// nonzero code leaves through the case's own os.Exit.
		exit(cli.Run(append([]string{"plan"}, args...)))
		return
	}
	if len(args) > 0 {
		switch args[0] {
		case "__server":
			exit(server.Run(args[1:]))
			return
		case "__pane":
			exit(pane.Run(args[1:]))
			return
		case "__client":
			// The client a restart hands the process to: same terminal, same
			// alternate screen. It is not a word anyone types, and it is not in
			// the man page, so the resumed start has no flag to document.
			exit(client.RunResumed(attachName(args[1:])))
			return
		case "__probe":
			exit(runProbe(args[1:]))
			return
		case "__update-check":
			client.RunUpdateCheck()
			return
		case "__version-compare":
			// The release script asks the module's own comparator rather than
			// carrying a second semver in bash. It prints -1, 0 or 1.
			exit(versionCompare(args[1:]))
			return
		case "-h", "--help", "help":
			if len(args) == 1 {
				fmt.Print(clidoc.UsageText())
				return
			}
			topic := strings.Join(args[1:], " ")
			if topic == "msg" {
				fmt.Print(clidoc.MsgSubcommands())
				return
			}
			if help := clidoc.VerbHelp(topic); help != "" {
				fmt.Print(help)
				return
			}
			exit(fmt.Errorf("no help topic %q", topic))
			return
		}
	}
	exit(cli.Run(args))
}

// invokedAsPlan reports whether the process was started under the old binary
// name. Only the base name counts, so a path, a $PATH lookup and a symlink all
// land on the same check, and argv[0] `dm` never enters this branch.
func invokedAsPlan() bool {
	return filepath.Base(os.Args[0]) == "dungeon"
}

// attachName reads the -s of a __client command line. It is the one flag the
// resumed client takes, and the caller is this binary, so a bad one is a bug
// and not a refusal to explain.
func attachName(args []string) string {
	name := "main"
	for i := 0; i < len(args); i++ {
		if args[i] == "-s" && i+1 < len(args) {
			name = args[i+1]
			i++
		}
	}
	return name
}

func exit(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "dm:", err)
		os.Exit(1)
	}
}

// versionCompare is the `dm __version-compare <a> <b>` process role: print -1, 0
// or 1 from version.Compare and exit 0. The release script uses it so the
// version order it enforces is the module's own, not a second semver in bash.
// It reads no file and touches no state.
func versionCompare(args []string) error {
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		return fmt.Errorf("__version-compare takes two versions, got %d", len(args))
	}
	fmt.Println(version.Compare(args[0], args[1]))
	return nil
}
