package main

import (
	"context"
	"net/http"
	"time"

	"github.com/opencharly/spec/spec"
)

// hostCheckCarrier holds what a check verb may ask about the deployment it checks.
type hostCheckCarrier struct {
	execFn       func() spec.DeployExecutor // live getter (SwapVenue-aware); accessed via Exec()
	mode         spec.CheckRunMode
	box          string
	vmName       string
	instance     string
	distros      []string
	dialTimeout  time.Duration
	httpBase     *http.Client
	addBg        func(pid int) // nil when there is no scenario context (a no-op AddBackground)
	candyDirs    map[string]string
	candyScanErr error
	// mcpProvide carries the deployment's mcp_provide declarations (P4, substrate-neutral
	// mcp: verb resolution): a VM/host venue has no podman-inspectable OCI label, so the
	// check env snapshot must carry the declarations itself. Populated from the wire env, and re-emitted by snapshotCheckEnv on every out-of-process
	// verb dispatch. Empty for container venues (the OCI label resolution path applies).
	mcpProvide []spec.CandyMCPProvide
}

func (c *hostCheckCarrier) Exec() spec.DeployExecutor { // live (SwapVenue-aware), nil-safe
	if c == nil || c.execFn == nil {
		return nil
	}
	return c.execFn()
}
func (c *hostCheckCarrier) Mode() spec.CheckRunMode      { return c.mode }
func (c *hostCheckCarrier) Box() string                  { return c.box }
func (c *hostCheckCarrier) Instance() string             { return c.instance }
func (c *hostCheckCarrier) Distros() []string            { return c.distros }
func (c *hostCheckCarrier) DialTimeout() time.Duration   { return c.dialTimeout }
func (c *hostCheckCarrier) HTTPClient() *http.Client     { return c.httpBase }
func (c *hostCheckCarrier) CandyDirs() map[string]string { return c.candyDirs }
func (c *hostCheckCarrier) CandyScanErr() error          { return c.candyScanErr }

// AddBg registers a host-side background PID (nil-safe: a no-op when there is no scenario context).
func (c *hostCheckCarrier) AddBg(pid int) {
	if c != nil && c.addBg != nil {
		c.addBg(pid)
	}
}

// VmTargetName is the name of the machine a check runs against: vmName, else the box.
func (c *hostCheckCarrier) VmTargetName() string {
	if c.vmName != "" {
		return c.vmName
	}
	return c.box
}

// MCPProvide returns the MCP servers that the deployment declares.
func (c *hostCheckCarrier) MCPProvide() []spec.CandyMCPProvide { return c.mcpProvide }

// hostVerbResolver finds a check verb in the registry and gives it the deployment it checks.
type hostVerbResolver struct {
	cc *hostCheckCarrier
	// endpointCleanups closes the ssh -L forwards that ResolveEndpoint opened for the current verb.
	endpointCleanups []func()
}

// RunProvisionAct runs a do:act state-provision verb's create/configure act; (_, false) means
// the verb has no act path (the walk falls through to the assert dispatch).
func (h *hostVerbResolver) RunProvisionAct(ctx context.Context, op *spec.Step, verb string) (spec.CheckResult, bool) {
	return h.runProvisionAct(ctx, op, verb)
}
