package main

import (
	"os"
	"strings"
	"testing"
)

// TestStepWindowCallSiteUsesTheClassSelector pins the WIRING, not just the helper
// mapping: the peer-call relay must pass the dispatch class to the window selector. A
// regression to the bare pluginInvokeNoProgress() would silently restore the short
// probe window for step installs while the mapping test stayed green.
func TestStepWindowCallSiteUsesTheClassSelector(t *testing.T) {
	src, err := os.ReadFile("plugin_host_service.go")
	if err != nil {
		t.Fatalf("reading plugin_host_service.go: %v", err)
	}
	body := string(src)
	if !strings.Contains(body, "idleBoundedContext(ctx, pluginInvokeNoProgressFor(class, row), activity)") {
		t.Fatal("the dispatch call site does not pass the class to the idle-window selector")
	}
	if strings.Contains(body, "idleBoundedContext(ctx, pluginInvokeNoProgress(), activity)") {
		t.Fatal("the dispatch call site still uses the bare probe window")
	}
}
