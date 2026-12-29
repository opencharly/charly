package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/opencharly/spec/lock"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// TestALeaseCounts (D-HW-12) while a command holds the lock of its deployment, and after that until the driver says that
// the deployment is stopped or absent. Without an answer it counts.
func TestALeaseCounts(t *testing.T) {
	says := func(state string, err error) func(*testing.T, *changeDriver) {
		return func(_ *testing.T, driver *changeDriver) {
			driver.status = func(spec.Ref) (string, error) { return state, err }
		}
	}
	for name, c := range map[string]struct {
		is     func(*testing.T, *changeDriver)
		counts bool
		asked  int
	}{
		"it runs":                   {says("running", nil), true, 1},
		"it is stopped":             {says("stopped", nil), false, 1},
		"it is absent":              {says("absent", nil), false, 1},
		"its driver fails":          {says("", errors.New("the engine is broken")), true, 1},
		"its driver says something": {says("\"}, {", nil), true, 1},
		"a command holds its lock": {func(t *testing.T, driver *changeDriver) {
			release, err := lockDeployment("app")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = release() })
		}, true, 0},
		"its lock cannot be asked": {func(t *testing.T, _ *changeDriver) { noLock(t, "app.lock") }, true, 0},
		"no document has it": {func(*testing.T, *changeDriver) {
			delete(theProject.outcome.Load().project.named, "app")
		}, true, 0},
		"the local document cannot be read": {func(t *testing.T, _ *changeDriver) {
			delete(theProject.outcome.Load().project.named, "app")
			if err := os.WriteFile(filepath.Join(os.Getenv("CHARLY_CONFIG_HOME"), spec.UnifiedFileName), []byte("a: ["), 0o600); err != nil {
				t.Fatal(err)
			}
		}, true, 0},
	} {
		driver, _, _ := publishing(t, "app: {pod: {description: d, from: web}}\nother: {pod: {description: d, from: web}}\n", "")
		other := receiptOf(t, "other")
		c.is(t, driver)
		if counts := other.leaseCounts(other.ctx, "app"); counts != c.counts || len(driver.asked) != c.asked {
			t.Errorf("%s: it counts: %t; the driver was asked about %v", name, counts, driver.asked)
		}
	}
}

// noLock puts a directory where a file is that the lock of a deployment needs.
func noLock(t *testing.T, file string) {
	t.Helper()
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "deployments", file), 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestALockThatCannotBeAsked is an error for who asks and for who takes it, whichever file is not there.
func TestALockThatCannotBeAsked(t *testing.T) {
	for _, file := range []string{"app.lock", ".app.gate", ""} {
		aStateRoot(t)
		if file == "" {
			t.Setenv("XDG_STATE_HOME", "")
			t.Setenv("HOME", "") // so no state root either
		} else {
			noLock(t, file)
		}
		if held, err := deploymentHeld("app"); held || err == nil {
			t.Errorf("without %q it is held: %t, %v", file, held, err)
		}
		if release, err := lockDeployment("app"); err == nil {
			t.Errorf("without %q it is locked: %v", file, release())
		}
	}
}

// TestAProbeIsNoHolder (D-DEP-4): who takes the lock of a deployment while another command asks whether it is held waits
// for that, and gets it.
func TestAProbeIsNoHolder(t *testing.T) {
	aStateRoot(t)
	noLock(t, "") // the directory of them
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		t.Fatal(err)
	}
	path := deploymentLockPath(state, "app")
	ungate, err := gateLock(path)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := lock.AcquireFileLock(path, false)
	if err != nil {
		t.Fatal(err)
	}
	took := make(chan error, 1)
	go func() {
		release, err := lockDeployment("app")
		if err == nil {
			err = release()
		}
		took <- err
	}()
	select {
	case err := <-took:
		t.Fatalf("it does not wait: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := errors.Join(probe(), ungate(), <-took); err != nil {
		t.Error(err)
	}
	if held, err := deploymentHeld("app"); held || err != nil {
		t.Errorf("nobody holds it: %t, %v", held, err)
	}
}
