package main

import (
	"testing"
)

// TestVersionCmd_UnstampedReturnsError proves `charly version` exits non-zero (returns an error) on an
// UNSTAMPED binary so scripts can gate on it, and stays clean (nil) when stamped.
func TestVersionCmd_UnstampedReturnsError(t *testing.T) {
	cli := &CLI{}
	saved := BuildCalVer
	defer func() { BuildCalVer = saved }()

	BuildCalVer = "2026.154.0943"
	if err := (&VersionCmd{}).Run(cli); err != nil {
		t.Errorf("stamped VersionCmd.Run() = %v, want nil", err)
	}
	BuildCalVer = ""
	if err := (&VersionCmd{}).Run(cli); err == nil {
		t.Error("unstamped VersionCmd.Run() = nil, want a non-nil error (scripts gate on the non-zero exit)")
	}
}
