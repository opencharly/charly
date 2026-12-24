package main

import (
	"fmt"

	"github.com/opencharly/spec/spec"
)

// checkrun.go — the constructors of a check result.

// ---------------------------------------------------------------------------
// Result helpers
// ---------------------------------------------------------------------------

func passf(c *spec.Step, msg string) spec.CheckResult {
	return spec.CheckResult{Step: c, Status: spec.StatusPass, Message: msg}
}

func failf(c *spec.Step, format string, args ...any) spec.CheckResult {
	return spec.CheckResult{Step: c, Status: spec.StatusFail, Message: fmt.Sprintf(format, args...)}
}

func skipf(c *spec.Step, msg string) spec.CheckResult {
	return spec.CheckResult{Step: c, Status: spec.StatusSkip, Message: msg}
}
