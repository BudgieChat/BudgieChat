// Package buildinfo tells which commit a binary was built from.
package buildinfo

import "runtime/debug"

// Revision is the first 12 letters of the commit, with "+dirty" when the tree had
// uncommitted changes. It is "" when go did not record one, as with go run.
func Revision() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	rev, dirty := "", ""
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value[:min(12, len(s.Value))]
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "+dirty"
			}
		}
	}
	if rev == "" {
		return ""
	}
	return rev + dirty
}
