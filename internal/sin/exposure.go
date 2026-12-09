package sin

// Exposure is how far a tool reaches the model. sin's four names are its own:
// a direct tool is declared on every request, a deferred one waits for a
// search, a codemode one is reachable from a code script, and a hidden one has
// no door at all.

// Exposure is one tool's reach.
type Exposure string

const (
	// ExposureDirect is declared to the model on every request.
	ExposureDirect Exposure = "direct"
	// ExposureDeferred is not declared; a search loads it into a request.
	ExposureDeferred Exposure = "deferred"
	// ExposureCodemode is not declared; a code script calls it by name.
	ExposureCodemode Exposure = "codemode"
	// ExposureHidden is registered and shown, and no door reaches it.
	ExposureHidden Exposure = "hidden"
)

// defaultExposure is a server that names none: codemode, as pi's is. A server
// then costs no prompt token until a script or a search asks for a tool.
const defaultExposure = ExposureCodemode

// exposureNames is the set a file may write, for the refusal that names it.
const exposureNames = "direct, deferred, codemode or hidden"

// parseExposure reads one exposure name.
func parseExposure(v string) (Exposure, bool) {
	switch Exposure(v) {
	case ExposureDirect, ExposureDeferred, ExposureCodemode, ExposureHidden:
		return Exposure(v), true
	}
	return "", false
}

// Override is one `tool-exposure` child: a pattern and the exposure it gives
// every tool it matches.
type Override struct {
	Pattern  string
	Exposure Exposure
}

// exposureFor resolves one tool's exposure from its server. An exact name
// beats every pattern, and the first pattern that matches wins over the later
// ones. A server that names nothing is codemode.
func (s MCPServer) exposureFor(tool string) Exposure {
	for _, e := range s.Overrides {
		if e.Pattern == tool {
			return e.Exposure
		}
	}
	for _, e := range s.Overrides {
		if globMatch(e.Pattern, tool) {
			return e.Exposure
		}
	}
	if s.Exposure == "" {
		return defaultExposure
	}
	return s.Exposure
}

// globMatch matches a tool name against a pattern. A * stands for any run of
// characters and every other byte stands for itself. Tool names are short, so
// the walk is the plain one.
func globMatch(pattern, name string) bool {
	for len(pattern) > 0 {
		if pattern[0] != '*' {
			if len(name) == 0 || name[0] != pattern[0] {
				return false
			}
			pattern, name = pattern[1:], name[1:]
			continue
		}
		rest := pattern[1:]
		for i := 0; i <= len(name); i++ {
			if globMatch(rest, name[i:]) {
				return true
			}
		}
		return false
	}
	return len(name) == 0
}
