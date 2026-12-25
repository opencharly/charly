package main

// BuildCalVer is the CalVer build identity of THIS binary, injected at compile
// time via `-ldflags "-X main.BuildCalVer=<calver>"` (see scripts/bootstrap-charly.sh,
// which derives it from the git commit date through scripts/calver.sh — the
// same value the distro repos' packaging workflows stamp as the release version).
// Empty for an unstamped build (`go build` / `go test` without the ldflag).
//
// `charly version` prints it and never the clock: two different binaries must never claim the same version, and
// a newer build sorts higher.
var BuildCalVer string

// CharlyVersion returns the stamped BuildCalVer, or "unknown" for a build without the stamp, which ParseCalVer
// refuses. It never falls back to the clock, which names the moment of the call and not the binary.
func CharlyVersion() string {
	if BuildCalVer != "" {
		return BuildCalVer
	}
	return "unknown"
}
