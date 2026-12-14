package buildinfo

import (
	"fmt"
	"runtime/debug"
)

var (
	Version = "dev"
	Commit  = "unknown"
)

// ReadsSince is the oldest Tasks release that can read everything this engine
// writes. Bump it in the same change that widens what the engine stores (a new
// recur or lead spelling, a new key whose absence an older engine can't
// tolerate), naming the release that will ship the change. Clients such as
// Daymark show it to say which Tasks a shared library needs. 1.22.0 is the
// first release that keeps a newer value in a known field (ADR 0020) and reads
// a yearly repeat on several dates. 1.26.0 is the first release that reads an
// agent delegation with no mode, which a task reserved for a named agent may
// carry: an older `check` refuses that marker, and with it every write to the
// library.
const ReadsSince = "1.26.0"

func init() {
	info, _ := debug.ReadBuildInfo()
	Version = resolvedVersion(Version, info)
}

func resolvedVersion(linked string, info *debug.BuildInfo) string {
	if linked != "dev" || info == nil {
		return linked
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs" {
			return linked
		}
	}
	if version := info.Main.Version; version != "" && version != "(devel)" {
		return version
	}
	return linked
}

func String(name string) string {
	if Commit == "" || Commit == "unknown" {
		return fmt.Sprintf("%s %s", name, Version)
	}
	return fmt.Sprintf("%s %s (%s)", name, Version, Commit)
}
