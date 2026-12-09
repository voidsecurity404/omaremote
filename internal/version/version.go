// Package version carries build metadata stamped in by the linker.
package version

// Set with -ldflags "-X omaremote/internal/version.Version=..."
var (
	Version = "0.1.2-dev"
	Commit  = "unknown"
)

// String returns a human readable version.
func String() string {
	if Commit == "unknown" || Commit == "" || Commit == Version {
		return Version
	}
	return Version + " (" + Commit + ")"
}
