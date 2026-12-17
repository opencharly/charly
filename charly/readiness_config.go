package main

import (
	"fmt"
	"os"
	"sync"

	"github.com/opencharly/spec/poll"
)

// The host/guest executors (spec/exec) resolve their wait bounds through
// poll.ReadinessProvider. Point it at loadedReadiness so every executor reads the same resolved
// bounds this process uses.
func init() {
	poll.ReadinessProvider = loadedReadiness
}

// readiness_config.go — charly core's readiness ENTRY. The resolver AND the CHARLY_READINESS_*
// field table live ONCE in poll (ResolveReadiness). The bounds come from the CHARLY_READINESS_*
// environment over the named fallbacks: no document carries readiness bounds (DESIGN D-DEF-1 /
// D-DEF-2 admit no document `defaults:` block), so the resolver is handed no configuration block.

var (
	readinessOnce   sync.Once
	readinessCached poll.ResolvedReadiness
)

// loadedReadiness resolves this process's readiness bounds ONCE, from the CHARLY_READINESS_*
// environment over the named fallbacks. An invalid override is reported on stderr.
func loadedReadiness() poll.ResolvedReadiness {
	readinessOnce.Do(func() {
		rr, err := poll.ResolveReadiness(nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "readiness config invalid (%v)\n", err)
		}
		readinessCached = rr
	})
	return readinessCached
}
