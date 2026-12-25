package main

import (
	"fmt"
	"os"
	"testing"
)

// TestMain gives every test a config home of its own, so no test reads or writes the local document of the
// user who runs it. A test that needs a config home of its own sets XDG_CONFIG_HOME itself.
func TestMain(m *testing.M) {
	configHomeDir, err := os.MkdirTemp("", "charly-test-xdg-config-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "TestMain: create per-run XDG_CONFIG_HOME temp dir: %v\n", err)
		os.Exit(1)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", configHomeDir); err != nil {
		_ = os.RemoveAll(configHomeDir)
		fmt.Fprintf(os.Stderr, "TestMain: set XDG_CONFIG_HOME: %v\n", err)
		os.Exit(1)
	}

	// CHARLY_CONFIG_HOME takes precedence over XDG_CONFIG_HOME for charly's config root
	// (D-STORE-1), so an inherited value would take the tests out of the directory above and into
	// the caller's own. Clear it; a test that wants it sets it itself.
	if err := os.Unsetenv("CHARLY_CONFIG_HOME"); err != nil {
		_ = os.RemoveAll(configHomeDir)
		fmt.Fprintf(os.Stderr, "TestMain: unset CHARLY_CONFIG_HOME: %v\n", err)
		os.Exit(1)
	}

	// os.Exit runs no deferred calls, so the temp-dir cleanup must happen BEFORE it,
	// around the captured m.Run() code — not via defer.
	code := m.Run()
	_ = os.RemoveAll(configHomeDir)
	os.Exit(code)
}
