package main

import (
	"sync"
	"testing"
)

// Asking whether a deployment is held never makes a command that takes its lock fail (D-DEP-4).
func TestAProbeIsNoHolderOfTheDeployment(t *testing.T) {
	t.Setenv("CHARLY_STATE_HOME", t.TempDir())
	done := make(chan struct{})
	var probes sync.WaitGroup
	for range 4 {
		probes.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if _, err := deploymentHeld("web"); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	defer probes.Wait()
	defer close(done)
	for i := range 500 {
		release, err := lockDeployment("web")
		if err != nil {
			t.Fatalf("take %d beside the probes: %v", i, err)
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
}
