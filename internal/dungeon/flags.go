package dungeon

import (
	"dm/internal/dispatch"
	"flag"
	"io"
	"strings"
	"time"
)

// The flag helpers every command shares: parsing that lets flags follow
// positionals, the flag sets, and the --plan and --state pair.

// parseMixed lets flags follow positionals. The stdlib flag package stops at
// the first positional, and `dungeon set unit ATOM1 working --note x` is the
// shape people type.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue // let Parse report the unknown flag
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return pos, nil
}

// flagSet reports whether the named flag was passed. The flag set is shared
// between commands, so a path that cannot use a flag must ask whether it was
// set rather than compare a default.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// muxFlag lets a command name a backend. dm is the only one, and the flag is
// kept so an old brief that passes --mux dm still runs. It is read through
// openMux, never here.
func muxFlag(fs *flag.FlagSet) *string {
	return fs.String("mux", "", "the multiplexer backend; dm is the only one")
}

func planFlags(fs *flag.FlagSet) (*string, *string) {
	return planFlag(fs), stateFlag(fs)
}

// planFlag registers --plan. A command that resolves the plan and never reads
// the state path calls it with stateFlag, so every plan command takes the same
// flags.
func planFlag(fs *flag.FlagSet) *string {
	return fs.String("plan", "", "path to the plan")
}

func stateFlag(fs *flag.FlagSet) *string {
	return fs.String("state", "", "path to state.json (default: beside the plan)")
}

func dispatchFlags(fs *flag.FlagSet, statePath *string) (*dispatch.DispatchOpts, *string) {
	o := &dispatch.DispatchOpts{}
	plan := fs.String("plan", "", "path to the plan")
	fs.StringVar(statePath, "state", "", "path to state.json (default: beside the plan)")
	fs.DurationVar(&o.Timeout, "timeout", 30*time.Minute, "how long next may wait for lanes")
	fs.DurationVar(&o.AcceptTimeout, "accept-timeout", 10*time.Minute, "how long one accept command may run")
	fs.DurationVar(&o.Poll, "poll", 2*time.Second, "how often to look at the lanes")
	fs.StringVar(&o.Backend, "mux", "", "the multiplexer backend; dm is the only one")
	return o, plan
}
