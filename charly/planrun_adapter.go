package main

import (
	"context"
	"net/http"
	"time"

	"github.com/opencharly/spec/spec"
)

// hostCheckCarrier is the spec-backed carrier that backs a hostVerbResolver's live CheckContext
// legs (Exec/Mode/HTTPDo/Box/Instance/Distros/DialTimeout/AddBackground) WITHOUT core referencing
// kit.Runner (#55 CHECK-ENGINE cone — the reverse-channel rendezvous no longer imports the engine).
// It carries the CheckEnv scalars plus a LIVE exec getter (SwapVenue-aware: a live plan drive
// captures the running kit.Runner so a cross-deployment `on:`/${HOST:member} step's mid-plan venue
// swap is reflected — a FROZEN executor was the check-k3s-vm cross-deployment SIGSEGV class) + the
// host HTTP base client + a nil-safe background-PID sink. In PRODUCTION the reverse-channel path
// (plugin_dispatch_reverse.go — from the wire CheckEnv snapshot, fixed venue) is now the SOLE
// producer: the in-proc plan drive that once also filled it (checkrun.go newCheckRunner, projected
// off a live kit.Runner) moved PLUGIN-SIDE (command:check OpVerifyChecks, #55 CHECK-ENGINE cone Unit
// 2) and survives only as the test-only carrierFromRunner (checkrun_helpers_test.go). Zero kit in
// the carrier itself.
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
	// check env snapshot must carry the declarations itself. Populated from the wire env
	// (plugin_dispatch_reverse.go) — the plugin-side live-VM gathers seed it from the
	// resolved vm template — and re-emitted by snapshotCheckEnv on every out-of-process
	// verb dispatch. Empty for container venues (the OCI label resolution path applies).
	mcpProvide []spec.CandyMCPProvide
}

// The accessors mirror the kit.Runner method names the check dispatch reads, so the reverse-channel
// + host-verb-resolver call sites are a clean field-name swap (kr→cc), not a re-shape.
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

// VmTargetName mirrors kit.Runner.VmTargetName: the VM domain-target (vmName, else box) the host
// vm/spice/libvirt legs hand the plugin.
func (c *hostCheckCarrier) VmTargetName() string {
	if c.vmName != "" {
		return c.vmName
	}
	return c.box
}

// MCPProvide mirrors kit.Runner.MCPProvide: the deployment's mcp_provide declarations the
// check env carries for VM/host venues (plugin-side seeded; see the struct field comment).
func (c *hostCheckCarrier) MCPProvide() []spec.CandyMCPProvide { return c.mcpProvide }

// planrun_adapter.go — the host seams the check-engine plan walk (kit.RunOne/RunPlan) drives
// through. The walk lives in sdk/kit and consumes the runner (kit.Runner, kit.PlanContext) plus
// two host-supplied interfaces: kit.VerbResolver (verb dispatch, satisfied by the core provider
// registry) and kit.PlanGrammar (the VerbCatalog do-mode/context grammar). The grammar the walk
// consults (VerbCatalog / opEffectiveContexts) and the verb dispatch (the
// provider registry) STAY in core behind these seams.

// hostVerbResolver is the verb-dispatch seam — the ONE thing the walk needs from the core
// provider registry — plus the host machinery a live-container verb reaches THROUGH the check
// context: the reverse-leg endpoint/graphics/cluster/image-label resolution (check_endpoint_
// resolve.go), the out-of-process verb Invoke (provider_checkenv.go), the do:act runner
// (checkrun_act.go), and the committed-APK anchoring (checkrun_charly_verbs.go). It holds the
// spec-backed hostCheckCarrier (the CheckContext engine-state legs, projected off the live venue —
// NOT kit.Runner, so this rendezvous imports only spec) and OWNS the per-Invoke endpointCleanups
// (the host reverse-leg lifecycle — which a plugin module lacks the machinery for).
type hostVerbResolver struct {
	cc *hostCheckCarrier
	// endpointCleanups holds the ssh -L forwards opened by the ResolveEndpoint/ResolveGraphics
	// reverse-legs DURING the current verb's Invoke; invokeVerbProvider closes them AFTER the
	// Invoke returns (the forward must outlive the plugin's dial). Per-Invoke.
	endpointCleanups []func()
}

// RunVerb resolves the step's verb word in the provider registry and runs it: an in-proc
// CheckVerbProvider through its typed RunVerb (threaded the live host check context), an
// out-of-process provider through its `check` row (#CheckInput -> #CheckOutput). (_, false, nil)
// means no such verb is registered — the walk reports the step as an unknown-verb skip.
func (h *hostVerbResolver) RunVerb(ctx context.Context, step *spec.Step) (spec.CheckOutput, bool, error) {
	prov, ok := providerRegistry.ResolveVerb(step.Verb)
	if !ok {
		return spec.CheckOutput{}, false, nil
	}
	if cv, ok := prov.(CheckVerbProvider); ok {
		res := cv.RunVerb(ctx, h, step)
		out := spec.CheckOutput{Stdout: res.CapturedValue, Stderr: res.Message}
		if res.Status != spec.StatusPass {
			out.ExitStatus = 1
		}
		return out, true, nil
	}
	out, err := h.invokeVerbProvider(ctx, prov, step.Verb, step)
	return out, true, err
}

// RunProvisionAct runs a do:act state-provision verb's create/configure act; (_, false) means
// the verb has no act path (the walk falls through to the assert dispatch).
func (h *hostVerbResolver) RunProvisionAct(ctx context.Context, op *spec.Step, verb string) (spec.CheckResult, bool) {
	return h.runProvisionAct(ctx, op, verb)
}

// There is no venueResolver — no `on:` DRIVER venue → kit.VenueResolver adapter for an IN-PROC
// plan drive: the deploy-scope check DRIVE runs
// PLUGIN-SIDE (command:check OpVerifyChecks), where candy/plugin-check's pluginVenueResolver +
// members.go rebuild the cross-deployment resolution over the check reverse channel. The core
// venue-resolution cluster lives nowhere in charly.
