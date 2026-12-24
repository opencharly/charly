package main

import (
	"net/http"
	"time"

	"github.com/opencharly/spec/spec"
)

// hostVerbResolverFor builds a *hostVerbResolver over a hostCheckCarrier with the given venue executor, mode and
// distribution tags. dialTimeout and httpBase have kit.NewRunner's defaults (3s / 10s).
func hostVerbResolverFor(exec spec.DeployExecutor, mode spec.CheckRunMode) *hostVerbResolver {
	return &hostVerbResolver{cc: &hostCheckCarrier{
		execFn:      func() spec.DeployExecutor { return exec },
		mode:        mode,
		dialTimeout: 3 * time.Second,
		httpBase:    &http.Client{Timeout: 10 * time.Second},
	}}
}

// cmdOp builds the signed native run arm for command fixtures.
func cmdOp(command string) spec.Step {
	return spec.Step{Run: "run command", Command: command}
}

func cmdOpP(command string) *spec.Step {
	step := cmdOp(command)
	return &step
}
