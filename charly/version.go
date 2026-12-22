package main

// BuildCalVer is the CalVer build identity of THIS binary, injected at compile
// time via `-ldflags "-X main.BuildCalVer=<calver>"` (see scripts/bootstrap-charly.sh,
// which derives it from the git commit date through scripts/calver.sh — the
// same value the distro repos' packaging workflows stamp as the release version).
// Empty for an unstamped build (`go build` / `go test` without the ldflag).
//
// This is the binary's TRUE identity — frozen at build time — as opposed to
// ComputeCalVer() below, which is a wall-clock readout of the current moment.
// `charly version` reports BuildCalVer, never the clock: two different binaries must
// never claim the same version, and a newer build must sort higher so a CalVer
// comparison is a RELIABLE freshness signal (a content checksum tells you
// "different" but never "newer" — useless for deciding which charly to keep).
var BuildCalVer string

// CharlyVersion returns the CalVer identity of this `charly` binary. It is the stamped
// BuildCalVer when present; otherwise "unknown" (an unstamped dev/test build —
// ParseCalVer rejects it, so freshness comparisons treat it as older than every
// real CalVer). It NEVER falls back to the wall clock: the clock identifies the
// moment of invocation, not the binary, and that conflation is exactly the
// defect this replaces.
func CharlyVersion() string {
	if BuildCalVer != "" {
		return BuildCalVer
	}
	return "unknown"
}
