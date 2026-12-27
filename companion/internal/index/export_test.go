package index

// BackendsFor exposes backendsFor to the external test package.
var BackendsFor = backendsFor

// Tests must not depend on where the machine running them keeps its home
// directory, so the home boost is off unless a test turns it on.
func init() { homeDir = "" }

// SetHomeDir sets the directory treated as the user's home for scoring and
// returns a function that restores the previous value.
func SetHomeDir(dir string) (restore func()) {
	prev := homeDir
	homeDir = dir
	return func() { homeDir = prev }
}
