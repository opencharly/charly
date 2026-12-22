package main

import (
	"testing"
)

// TestVersionCmd_UnstampedReturnsError: `charly version` fails on an unstamped binary, so a script can tell.
func TestVersionCmd_UnstampedReturnsError(t *testing.T) {
	saved := BuildCalVer
	defer func() { BuildCalVer = saved }()

	BuildCalVer = "2026.154.0943"
	if err := (&VersionCmd{}).Run(); err != nil {
		t.Errorf("stamped VersionCmd.Run() = %v, want nil", err)
	}
	BuildCalVer = ""
	if err := (&VersionCmd{}).Run(); err == nil {
		t.Error("unstamped VersionCmd.Run() = nil, want a non-nil error (scripts gate on the non-zero exit)")
	}
}
