package main

import (
	"context"
	"strings"
	"testing"
)

// TestInvokeRowRunIsSubcommandOnly pins the row-class guard: the `run` row belongs to a subcommand,
// so a verb (or any other class) sent opRun is refused before any client call.
func TestInvokeRowRunIsSubcommandOnly(t *testing.T) {
	_, err := invokeRow(context.Background(), nil, ClassVerb, "gpu", "", "", opRun, nil)
	if err == nil || !strings.Contains(err.Error(), "has no run method") {
		t.Fatalf("invokeRow(verb, opRun) err = %v, want the subcommand-only refusal", err)
	}
}
