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

// prepareTests puts the roots of charly and what it searches below home, so no test reads or writes those of the user who
// runs it, or waits for a lock that another charly of that user has. The cache is one of them: its store has one index,
// which each project of a test would make longer for every charly of the user. The variables of charly come before those
// of XDG (D-STORE-1), so an inherited one is cleared, but for the runtime root: other programs use that of XDG too.
func prepareTests(home string) error {
	// Go's build cache follows XDG_CACHE_HOME, and a build in an empty one compiles every dependency again.
	if err := pinGoBuildCache(); err != nil {
		return err
	}
	for _, name := range []string{
		"CHARLY_CACHE_HOME", "CHARLY_CACHE_DIR", "CHARLY_CONFIG_HOME", "CHARLY_CONFIG_DIRS", "CHARLY_DATA_HOME",
		"CHARLY_DATA_DIRS", "CHARLY_STATE_HOME", "CHARLY_REPO_CACHE",
	} {
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	for name, dir := range map[string]string{
		"XDG_CACHE_HOME": "cache", "XDG_CONFIG_HOME": "config", "XDG_CONFIG_DIRS": "config-dirs", "XDG_DATA_HOME": "data",
		"XDG_DATA_DIRS": "data-dirs", "XDG_STATE_HOME": "state", "CHARLY_RUNTIME_DIR": "runtime",
	} {
		if err := os.Setenv(name, filepath.Join(home, dir)); err != nil {
			return err
		}
	}
	// The tests ask Go about this module, and not about the workspace around it.
	return os.Setenv("GOWORK", "off")
}

// TestTheRootsAreTheTestsOwn: what a test writes below a root of charly does not reach the user who runs it, whatever
// variables that one has set.
func TestTheRootsAreTheTestsOwn(t *testing.T) {
	theirs := t.TempDir()
	for _, name := range []string{"CONFIG_HOME", "DATA_HOME", "STATE_HOME", "CACHE_HOME", "CACHE_DIR"} {
		t.Setenv("CHARLY_"+name, theirs)
		t.Setenv("XDG_"+name, theirs)
	}
	if err := prepareTests(testHome); err != nil {
		t.Fatal(err)
	}
	for _, root := range []storeroot.Root{storeroot.RootConfig, storeroot.RootData, storeroot.RootState, storeroot.RootCache, storeroot.RootRuntime} {
		dir, err := storeroot.Dir(root)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(dir, testHome+string(filepath.Separator)) {
			t.Errorf("a root of the tests is %s", dir)
		}
	}
	for _, root := range []storeroot.Root{storeroot.RootConfig, storeroot.RootData} {
		dirs, err := storeroot.Dirs(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range dirs {
			if !strings.HasPrefix(dir, testHome+string(filepath.Separator)) {
				t.Errorf("a directory the tests search is %s", dir)
			}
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
