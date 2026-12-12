package cli

import (
	"dm/internal/clidoc"
	"dm/internal/client"
	"dm/internal/transport"
	"dm/internal/wire"
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

// runSessionVerb runs attach and new, which share their flags, their name
// resolution and their layout start. attach hands the session to a client;
// new asks it once for its name and prints the answer.
func runSessionVerb(root, verb string, args []string) error {
	name := verb
	if name == "a" {
		name = "attach"
	}
	c := newFlagsAt(root, name)
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(1); err != nil {
		return err
	}
	session := c.session
	if len(c.args) > 0 {
		session = c.args[0]
	}
	layoutPath, target, err := startLayout(c, session)
	if err != nil {
		return err
	}
	if verb != "new" {
		return client.RunWithLayout(target, layoutPath)
	}
	m, err := transport.RPCWithLayout(target, layoutPath, wire.Msg{Action: "ping"})
	if err != nil {
		return err
	}
	var res struct {
		Session string `json:"session"`
	}
	_ = json.Unmarshal(m.Res, &res)
	fmt.Println(res.Session)
	return nil
}

// runWebVerb runs the web verb.
func runWebVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "web")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runWeb(c)
}

// runSizeVerb runs the size verb.
func runSizeVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "size")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(1); err != nil {
		return err
	}
	return runSize(c)
}

// runWatchVerb runs the watch verb.
func runWatchVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "watch")
	if err := c.parse(args); err != nil {
		return err
	}
	// The session may be the positional word or -s, the way kill reads it.
	if err := c.extraArg(1); err != nil {
		return err
	}
	return runWatch(c)
}

// runLsVerb runs the ls verb.
func runLsVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "ls")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runLs(c)
}

// runKillVerb runs the kill verb.
func runKillVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "kill")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(1); err != nil {
		return err
	}
	name := c.session
	if len(c.args) > 0 {
		name = c.args[0]
	}
	return transport.KillSession(name)
}

// runRestartVerb runs the restart verb.
func runRestartVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "restart")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(1); err != nil {
		return err
	}
	name := c.session
	if len(c.args) > 0 {
		name = c.args[0]
	}
	return transport.RestartSession(name)
}

// runResetVerb runs the reset verb.
func runResetVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "reset")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runReset(c)
}

// runUpgradeVerb runs the upgrade verb.
func runUpgradeVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "upgrade")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runUpgrade(c)
}

// runPurgeVerb runs the purge verb.
func runPurgeVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "purge")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runPurge(c)
}

// runProvisionCmd runs the provision verb.
func runProvisionCmd(root, verb string, args []string) error {
	c := newFlagsAt(root, "provision")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runProvision(c)
}

// runConfigVerb runs the config verb.
func runConfigVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "config")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runConfig(c)
}

// runVersionVerb runs the version verb.
func runVersionVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "version")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	return runVersion(c)
}

// runDoctorVerb runs the doctor verb.
func runDoctorVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "doctor")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(0); err != nil {
		return err
	}
	// Doctor's exit codes are its contract: 1 for a machine that
	// failed a required check, 2 for a doctor that could not run.
	// Both leave through os.Exit, the way wait mirrors the command it
	// ran, and main keeps its one error exit for a real error.
	code, err := runDoctor(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dm:", err)
		os.Exit(2)
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// runManVerb runs the man verb.
func runManVerb(root, verb string, args []string) error {
	fs := flag.NewFlagSet("man", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, clidoc.VerbHelp("man")) }
	out := fs.String("o", "", "write the page to this path, or - for stdout")
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("man: unexpected argument %q", fs.Arg(0))
	}
	page := clidoc.ManPage()
	if *out == "" || *out == "-" {
		fmt.Print(page)
		return nil
	}
	return os.WriteFile(*out, []byte(page), 0o644)
}

// runLlmsVerb runs the llms verb.
func runLlmsVerb(root, verb string, args []string) error {
	fs := flag.NewFlagSet("llms", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, clidoc.VerbHelp("llms")) }
	out := fs.String("o", "", "write the document to this path, or - for stdout")
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("llms: unexpected argument %q", fs.Arg(0))
	}
	doc := clidoc.LLMsText()
	if *out == "" || *out == "-" {
		fmt.Print(doc)
		return nil
	}
	return os.WriteFile(*out, []byte(doc), 0o644)
}

// runHtmlVerb runs the html verb.
func runHtmlVerb(root, verb string, args []string) error {
	fs := flag.NewFlagSet("html", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, clidoc.VerbHelp("html")) }
	out := fs.String("o", "", "write the page to this path, or - for stdout")
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		return fmt.Errorf("html: unexpected argument %q", fs.Arg(0))
	}
	return runHTML(*out)
}

// runExecVerb runs the exec verb.
func runExecVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "exec")
	if err := c.parse(args); err != nil {
		return err
	}
	if err := c.extraArg(1); err != nil {
		return err
	}
	raw := c.msgJSON
	if raw != "" && len(c.args) > 0 {
		return fmt.Errorf("exec: --action-json and the positional JSON are exclusive")
	}
	if raw == "" && len(c.args) > 0 {
		raw = c.args[0]
	}
	if raw == "" {
		return fmt.Errorf("exec needs a JSON action")
	}
	var req wire.Msg
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return fmt.Errorf("bad action JSON: %w", err)
	}
	return printRPC(c.session, req)
}

// runCensusVerb runs the census verb: its own flag set, rooted where the
// session tree is.
func runCensusVerb(root, verb string, args []string) error {
	c := newFlagsAt(root, "census")
	if err := c.parse(args); err != nil {
		return err
	}
	return runCensus(c)
}
