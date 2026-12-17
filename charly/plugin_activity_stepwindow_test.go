package main

import (
	"testing"

	"github.com/opencharly/spec/poll"
)

// TestRebuildDispatchUsesTheHeavyIdleWindow pins opencharly/charly#1322: a rebuild dispatch uses
// the heavy per-attempt window, while the rest of the roles keep the probe window.
func TestRebuildDispatchUsesTheHeavyIdleWindow(t *testing.T) {
	heavy := pluginInvokeNoProgressFor(ClassKind, opRebuildDispatch)
	if heavy != loadedReadiness().PerAttemptHeavy {
		t.Fatalf("pluginInvokeNoProgressFor(kind, rebuild) = %s, want the heavy window %s", heavy, loadedReadiness().PerAttemptHeavy)
	}
	if heavy <= poll.ReadinessNoProgressFallback {
		t.Fatalf("the rebuild window %s does not exceed the probe fallback %s", heavy, poll.ReadinessNoProgressFallback)
	}
	for _, role := range []ProviderClass{ClassKind, ClassVerb, ClassCommand, ClassType, ClassAPI, ClassHost} {
		if got := pluginInvokeNoProgressFor(role, ""); got != pluginInvokeNoProgress() {
			t.Fatalf("pluginInvokeNoProgressFor(%s) = %s, want the probe window %s", role, got, pluginInvokeNoProgress())
		}
	}
}
