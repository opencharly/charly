package main

import (
	"fmt"
	"os"
	"sync"

	"github.com/opencharly/spec/poll"
)

// The host/guest executors (spec/exec) resolve their wait bounds through
// poll.ReadinessProvider. Point it at loadedReadiness so every executor reads the same resolved
// bounds this process threads to its plugins.
func init() {
	poll.ReadinessProvider = loadedReadiness
}

// readiness_config.go — charly core's readiness ENTRY. The resolver AND the CHARLY_READINESS_*
// field table live ONCE in poll (ResolveReadiness + the PluginEnv emitter), shared with the
// out-of-process plugins. The bounds come from the CHARLY_READINESS_* environment over the named
// fallbacks: no document carries readiness bounds (the document `defaults:` block is retired by
// DESIGN D-DEF-1/D-DEF-2, and its readiness home is opencharly/spec#504), so the resolver is handed
// no configuration block.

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

// readinessPluginEnv emits the host's RESOLVED readiness as CHARLY_READINESS_* env entries, for
// threading into an out-of-process plugin's spawn env (LocalTransport.Connect) — the plugin's own
// poll.ResolveReadiness re-reads them. The emitter (poll.ResolvedReadiness.PluginEnv) lives in poll,
// beside the resolver.
func readinessPluginEnv() []string {
	return loadedReadiness().PluginEnv()
}
