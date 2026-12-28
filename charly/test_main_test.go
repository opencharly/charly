package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/storeroot"
)

// testHome is the directory the roots of the tests are in.
var testHome string

// TestMain runs the tests in roots of their own, or as the plugin process one of them starts.
func TestMain(m *testing.M) {
	servePluginOfTest()
	home, err := os.MkdirTemp("", "charly-test-home-")
	testHome = home
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	code := 1
	if err := prepareTests(home); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
	} else {
		code = m.Run()
	}
	if err := storekit.RemoveView(home); err != nil { // the views in its cache are read-only; os.Exit runs no deferred call
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		code = 1
	}
	os.Exit(code)
}

// prepareTests puts the roots of charly below home, so no test reads or writes those of the user who runs it, or waits
// for a lock that another charly of that user has. The variables of charly for a root come before those of XDG
// (D-STORE-1), so an inherited one is cleared.
func prepareTests(home string) error {
	// Go's build cache follows XDG_CACHE_HOME, and a build in an empty one compiles every dependency again.
	if err := pinGoBuildCache(); err != nil {
		return err
	}
	for _, root := range []string{"CACHE", "CONFIG", "DATA", "STATE"} {
		if err := os.Setenv("XDG_"+root+"_HOME", filepath.Join(home, strings.ToLower(root))); err != nil {
			return err
		}
		for _, name := range []string{"CHARLY_" + root + "_HOME", "CHARLY_" + root + "_DIR"} {
			if err := os.Unsetenv(name); err != nil {
				return err
			}
		}
	}
	// The tests ask Go about this module. In the workspace the same question, `go list -m all`, writes a
	// go.work.sum, which the repository does not have.
	return os.Setenv("GOWORK", "off")
}

// TestTheRootsAreTheTestsOwn: what a test writes below a root of charly does not reach the user who runs it.
func TestTheRootsAreTheTestsOwn(t *testing.T) {
	for _, root := range []storeroot.Root{storeroot.RootCache, storeroot.RootConfig, storeroot.RootData, storeroot.RootState} {
		dir, err := storeroot.Dir(root)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(dir, testHome+string(filepath.Separator)) {
			t.Errorf("a root of the tests is %s", dir)
		}
	}
}

// pinGoBuildCache sets GOCACHE, for every `go` the tests start, to the build cache of this host. Its default is
// $XDG_CACHE_HOME/go-build, so in a test that moves XDG_CACHE_HOME each build would start with an empty cache. A
// GOCACHE that is set stays. It runs before the first test, because `go env` answers for the environment of the
// moment.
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
