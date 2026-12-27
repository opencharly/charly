package main

import (
	"os"
	"path/filepath"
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

// TestVersionInBothForms (D-CLI-4).
func TestVersionInBothForms(t *testing.T) {
	saved, stdout := BuildCalVer, os.Stdout
	defer func() { BuildCalVer, os.Stdout = saved, stdout }()
	BuildCalVer = "2026.154.0943"
	for format, want := range map[string]string{"text": "2026.154.0943\n", "json": "{\"version\":\"2026.154.0943\"}\n"} {
		file := filepath.Join(t.TempDir(), "out")
		out, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = out
		err = (&VersionCmd{}).Run(&CLI{coreOptions: coreOptions{Format: format}})
		_ = out.Close()
		if got, _ := os.ReadFile(file); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v, want %q", format, got, err, want)
		}
	}
}
