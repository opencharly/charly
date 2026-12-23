package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain gives every test a config home of its own, so no test reads or writes the local document of the
// user who runs it. A test that needs a config home of its own sets XDG_CONFIG_HOME itself.
func TestMain(m *testing.M) {
	servePluginOfTest()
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

	// Go's build cache follows XDG_CACHE_HOME, which some tests move, and a build in an empty one compiles every
	// dependency again.
	if err := pinGoBuildCache(); err != nil {
		_ = os.RemoveAll(configHomeDir)
		fmt.Fprintf(os.Stderr, "TestMain: %v\n", err)
		os.Exit(1)
	}

	// The tests ask Go about this module. In the workspace the same question, `go list -m all`, writes a
	// go.work.sum, which the repository does not have.
	if err := os.Setenv("GOWORK", "off"); err != nil {
		_ = os.RemoveAll(configHomeDir)
		fmt.Fprintf(os.Stderr, "TestMain: set GOWORK: %v\n", err)
		os.Exit(1)
	}

	// os.Exit runs no deferred calls, so the temp-dir cleanup must happen BEFORE it,
	// around the captured m.Run() code — not via defer.
	code := m.Run()
	_ = os.RemoveAll(configHomeDir)
	os.Exit(code)
}

// pinGoBuildCache exports the toolchain's real build cache as GOCACHE for every child `go`
// the package's tests start. The default cache is $XDG_CACHE_HOME/go-build, so a test that
// relocates XDG_CACHE_HOME to a temp dir would otherwise start each build cold: one plugin
// end-to-end test takes 16.6 s that way and 2.3 s against a warm cache. A GOCACHE the
// environment already sets is the cache the run was given and is left alone. It must run
// before any test changes XDG_CACHE_HOME, because `go env` answers for the environment at the
// time it is asked.
func pinGoBuildCache() error {
	if os.Getenv("GOCACHE") != "" {
		return nil
	}
	out, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		return fmt.Errorf("go env GOCACHE: %w", err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return fmt.Errorf("go env GOCACHE printed no directory")
	}
	return os.Setenv("GOCACHE", dir)
}
