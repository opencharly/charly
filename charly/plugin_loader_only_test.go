package main

// plugin_loader_only_test.go — $CHARLY_PLUGIN_ONLY takes the package's plugin directory out of the search, which
// $CHARLY_PLUGIN_DIR alone does not.

import (
	"path/filepath"
	"testing"
)

// TestBakedPluginDirs_OnlyDropsTheFHSPath proves the flag removes the FHS directory from the
// search rather than merely reordering it. The FHS path being ABSENT is the whole capability;
// asserting only that the override is present would pass without the change.
//
// The test simulates a PACKAGED install (binary at /usr/bin/charly) so the FHS path is part of
// the search to begin with — the case $CHARLY_PLUGIN_ONLY exists to escape.
func TestBakedPluginDirs_OnlyDropsTheFHSPath(t *testing.T) {
	packagedInstallExe = "/usr/bin/charly"
	override := filepath.Join(t.TempDir(), "plugins")

	for _, tc := range []struct {
		name    string
		dir, on string
		want    []string
	}{
		{"unset: FHS only", "", "", []string{bakedPluginDir}},
		{"dir set: override first, FHS still searched", override, "", []string{override, bakedPluginDir}},
		{"only=1 with a dir: exactly the override", override, "1", []string{override}},
		{"only=1 with no dir: empty search", "", "1", nil},
		{"only=0 is not the flag", override, "0", []string{override, bakedPluginDir}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_PLUGIN_DIR", tc.dir)
			t.Setenv("CHARLY_PLUGIN_ONLY", tc.on)
			got := bakedPluginDirs()
			if len(got) != len(tc.want) {
				t.Fatalf("bakedPluginDirs() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("bakedPluginDirs()[%d] = %q, want %q (full: %v)", i, got[i], tc.want[i], got)
				}
			}
		})
	}
}

// TestBakedPluginDirs_OnlyIsExactMatch guards the flag against truthy-string drift: anything
// other than "1" must leave the FHS path on the search, so a typo fails closed (the package's
// plugins stay reachable) rather than silently hiding them from a deployed container.
func TestBakedPluginDirs_OnlyIsExactMatch(t *testing.T) {
	packagedInstallExe = "/usr/bin/charly"
	for _, v := range []string{"true", "yes", "TRUE", " 1", "1 ", "01"} {
		t.Setenv("CHARLY_PLUGIN_DIR", "")
		t.Setenv("CHARLY_PLUGIN_ONLY", v)
		got := bakedPluginDirs()
		if len(got) != 1 || got[0] != bakedPluginDir {
			t.Fatalf("CHARLY_PLUGIN_ONLY=%q: got %v, want the FHS path to remain (fail closed)", v, got)
		}
	}
}

// TestBakedPluginDirs_DevBuildSkipsFHSPath proves a dev/worktree binary (not installed at the
// FHS location) does NOT search the installed package's plugin dir — the issue #328 fix. A dev
// binary silently loading plugins built against a different charly version caused six weeks of
// API drift; the FHS path must be absent from the search for any non-packaged binary.
func TestBakedPluginDirs_DevBuildSkipsFHSPath(t *testing.T) {
	packagedInstallExe = "/tmp/charly-bin/charly" // a worktree/dev build
	for _, tc := range []struct {
		name    string
		dir, on string
		want    []string
	}{
		{"dev build, no override: FHS path skipped", "", "", nil},
		{"dev build, override: only the override", "/tmp/plugins", "", []string{"/tmp/plugins"}},
		{"dev build, only=1: empty search", "", "1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CHARLY_PLUGIN_DIR", tc.dir)
			t.Setenv("CHARLY_PLUGIN_ONLY", tc.on)
			got := bakedPluginDirs()
			if len(got) != len(tc.want) {
				t.Fatalf("bakedPluginDirs() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("bakedPluginDirs()[%d] = %q, want %q (full: %v)", i, got[i], tc.want[i], got)
				}
			}
		})
	}
}

// TestBakedPluginDirs_PackagedInstallIncludesFHSPath proves the FHS path stays on the search for
// a packaged install (binary at /usr/bin or /usr/local/bin) — the deployed-container case where
// the charly candy installs the binary to /usr/bin/charly and the package bakes plugins to
// /usr/lib/charly/plugins.
func TestBakedPluginDirs_PackagedInstallIncludesFHSPath(t *testing.T) {
	for _, exe := range []string{"/usr/bin/charly", "/usr/local/bin/charly"} {
		packagedInstallExe = exe
		t.Setenv("CHARLY_PLUGIN_DIR", "")
		t.Setenv("CHARLY_PLUGIN_ONLY", "")
		got := bakedPluginDirs()
		if len(got) != 1 || got[0] != bakedPluginDir {
			t.Fatalf("packaged install %s: got %v, want [%s]", exe, got, bakedPluginDir)
		}
	}
}
