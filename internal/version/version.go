// Package version carries build metadata stamped in by the linker.
package version

// Set with -ldflags "-X omaremote/internal/version.Version=..."
var (
	Version = "0.1.0-dev"
	Commit  = "unknown"
)

// String returns a human readable version.
func String() string {
	if Commit == "unknown" || Commit == "" {
		return Version
	}
	return Version + " (" + Commit + ")"
}
