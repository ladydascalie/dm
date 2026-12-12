//go:build darwin

package sinview

// Darwin binds holdsFile to the lsof answer. The build tag is the seam, the way
// internal/pane splits hup_unix.go from hup_js.go. holdsFileViaLsof itself lives
// in lsof.go untagged, so its parser is tested on every host.

func init() { holdsFile = holdsFileViaLsof }
