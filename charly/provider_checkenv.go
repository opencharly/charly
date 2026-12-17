package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/spec"
)

// spec.CheckEnv is the SERIALIZABLE subset of a *Runner that crosses the wire to an
// out-of-process verb provider. A *Runner cannot be marshalled (it holds a live
// DeployExecutor + closures), so a verb provider receives this snapshot as the
// Operation.Env. It carries only what a marshallable verb needs; verbs that reach
// host-side Runner internals (http/port-reachable/kill) stay in-process and are
// never routed to an out-of-proc provider.
//
// CUE-sourced (K1-unblock W3 Unit B, spec/schema/checkresult.cue's #CheckEnv) — the SAME
// generated shape sdk/checkverb.go's out-of-process decode, candy/plugin-check's
// InvokeProvider-backed VerbResolver marshal, and this file's own InvokeProvider detached-
// CheckContext construction (plugin_dispatch_reverse.go) all share — one CUE def + one
// generated struct (R3/SDD). Every consumer reads spec.CheckEnv directly.

func runModeName(m spec.CheckRunMode) string {
	switch m {
	case spec.CheckModeBox:
		return "box"
	default:
		return "live"
	}
}

// snapshotCheckEnv captures the serializable invocation context for a verb
// provider call.
func snapshotCheckEnv(cc *hostCheckCarrier, _ *spec.Step) *spec.CheckEnv {
	// Box is the verb's TARGET name across the wire. For a VM deployment it must be the per-deploy
	// DOMAIN IDENTITY (VmTargetName) — the out-of-process vm/spice/libvirt plugins prefix charly-
	// onto it to address the live domain and cannot LoadUnified to compute it themselves (the
	// go-libvirt shed dropped that in-core remap). A pod/kubernetes deployment leaves VmName empty,
	// so VmTargetName() == Box (unchanged).
	ce := &spec.CheckEnv{Box: cc.VmTargetName(), Instance: cc.Instance(), Distros: cc.Distros(), Mode: runModeName(cc.Mode()), DialTimeoutNs: int64(cc.DialTimeout()), MCPProvide: cc.MCPProvide(), CandyDirs: cc.CandyDirs()}
	// The container name is meaningful only for a live (non-box) run with a real box —
	// the same condition under which a live-container verb runs at all.
	if cc.Mode() != spec.CheckModeBox && cc.Box() != "" && cc.Box() != "." {
		ce.ContainerName = spec.ContainerNameInstance(spec.ResolveBoxName(cc.Box()), cc.Instance())
	}
	if de := cc.Exec(); de != nil {
		ce.Venue = de.Venue()
		ce.VenueKind = de.Kind()
	}
	return ce
}

// verbCheckOutput decodes a verb row's #CheckOutput JSON (D-ROLE-5: what one check call
// observed). A malformed payload is an error naming the verb.
func verbCheckOutput(raw json.RawMessage) (spec.CheckOutput, error) {
	var out spec.CheckOutput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return spec.CheckOutput{}, err
		}
	}
	return out, nil
}

// checkResultFromVerbReply maps a verb provider's row reply (#CheckOutput JSON) to the CheckResult
// the plan carries and the ledger records — the OUT-OF-PROCESS twin of checkResultFromVerb.
func checkResultFromVerbReply(word string, raw json.RawMessage) spec.CheckResult {
	out, err := verbCheckOutput(raw)
	if err != nil {
		return spec.CheckResult{Status: spec.StatusFail, Verb: word, Message: fmt.Sprintf("verb %q: decode result: %v", word, err)}
	}
	return checkResultFromVerb(nil, word, out)
}

// runPluginVerb dispatches the generic `plugin:` verb to its registered Provider
// (built-in OR out-of-tree, transport-invisible). This is the permanent plugin
// fall-through the foundation cutover (C0) adds; the built-in verb switch above is
// migrated into the registry in C1.
func (h *hostVerbResolver) runPluginVerb(ctx context.Context, c *spec.Step) spec.CheckResult {
	word := c.Verb
	res := spec.CheckResult{Verb: "plugin"}
	// BUILTIN SCHEMA GATE before ANY authored-input validation (the box-mode
	// ordering fix): a COMPILED-IN plugin unit registers its PROVIDERS at init()
	// (RegisterBuiltinPluginUnit) but its SERVED SCHEMA only through the sync.Once
	// loadBuiltinPluginUnits gate. A box-mode check run inside a fresh container
	// (charly check live on a deployed bed) reaches this dispatch through an entry
	// path that runs NO project plugin load, so connectBakedPlugin below resolves
	// the init-registered builtin provider IMMEDIATELY (registry hit, no connect)
	// and validation then ran against an EMPTY input-def registry — every
	// `plugin verb:*` check step failed with "no input def registered (schema not
	// loaded)" while the deploy phase (whose loadDeployPlugins path runs the gate)
	// passed. Gate BEFORE any resolve/validation — the SAME idempotent gate the
	// kind-class dispatch already runs (provider_kind_invoke.go runPluginKind).
	// Idempotent (sync.Once); an out-of-process/baked unit is unaffected (its
	// schema registers at connect, still before validation). A broken builtin
	// schema fails the verb loudly, never silently.
	if err := loadBuiltinPluginUnits(); err != nil {
		res.Status = spec.StatusFail
		res.Message = "builtin plugin schema gate: " + err.Error()
		return res
	}
	// connectBakedPlugin (not a bare ResolveVerb) so a BAKED verb plugin resolves
	// project-lessly inside a deployed container / on a host where it is installed alongside
	// charly — additive: a registry hit returns immediately, and with no baked binary it is a
	// plain ResolveVerb miss.
	prov, ok := connectBakedPlugin(ClassVerb, word, "")
	if !ok {
		// An unresolved plugin verb is a FAILURE, not a skip — a bed asserting a
		// plugin verb that never registered must go red, not fake-green (mirrors
		// the unresolvable-${HOST:...} rule).
		res.Status = spec.StatusFail
		res.Message = explainUnresolvedPluginWord(ClassVerb, word, "")
		return res
	}
	// Validate the authored plugin_input against the plugin's SERVED CUE schema
	// (base & plugin) BEFORE dispatch — a typo / missing / empty marker is a hard
	// failure here, never a silent runtime surprise. Transport-invisible: the def
	// comes from the process-wide schema set the load gate filled, identically for a
	// builtin and an external plugin.
	inputJSON := []byte("{}")
	if c.Input != nil {
		j, err := marshalJSON(c.Input)
		if err != nil {
			res.Status = spec.StatusFail
			res.Message = "plugin verb: marshal plugin_input: " + err.Error()
			return res
		}
		inputJSON = j
	}
	if err := validateAuthoredPluginInput(ClassVerb, word, inputJSON); err != nil {
		res.Status = spec.StatusFail
		res.Message = err.Error()
		return res
	}
	// A CheckVerbProvider plugin unit is IN-PROCESS and keeps the live check context: an
	// EXECUTION-NEEDING verb (one that reaches the executor / the host CheckContext)
	// dispatches via RunVerb, threaded the host verb resolver that cannot cross the wire.
	// Only an OUT-OF-PROCESS provider falls through to invokeVerbProvider, which marshals
	// the Op into the Invoke envelope (necessarily dropping the live host context).
	if cv, ok := prov.(CheckVerbProvider); ok {
		res = cv.RunVerb(ctx, h, c)
		res.Verb = "plugin"
		return res
	}
	out, err := h.invokeVerbProvider(ctx, prov, word, c)
	if err != nil {
		res.Status = spec.StatusFail
		res.Message = err.Error()
		return res
	}
	res = checkResultFromVerb(c, "plugin", out)
	return res
}

// invokeVerbProvider sends a verb's `check` row (#CheckInput) to prov and returns what the verb
// observed (#CheckOutput), applying no policy of its own (D-ROLE-5): the caller judges the output.
func (h *hostVerbResolver) invokeVerbProvider(ctx context.Context, prov Provider, word string, c *spec.Step) (spec.CheckOutput, error) {
	// The host reverse-leg endpoint cleanups open forwards during the call; drain them (LIFO)
	// after it returns — a forward must outlive the plugin's dial.
	h.endpointCleanups = nil
	defer h.runEndpointCleanups()
	ci := spec.CheckInput{Config: spec.Opaque{}, Venue: spec.VenueOutput{}, Phase: "deployment"}
	if m, ok := c.Input.(map[string]any); ok {
		ci.Config = m
	}
	if c.RunAs != "" {
		ci.Run_as = spec.Name(c.RunAs)
	}
	params, err := marshalJSON(ci)
	if err != nil {
		return spec.CheckOutput{}, fmt.Errorf("verb %q: marshal check input: %w", word, err)
	}
	ce := snapshotCheckEnv(h.cc, c)
	env, err := marshalJSON(ce)
	if err != nil {
		return spec.CheckOutput{}, fmt.Errorf("verb %q: marshal env: %w", word, err)
	}
	op := &Operation{Reserved: word, Op: opCheck, Params: params, Env: env}
	var out *Result
	de := h.cc.Exec()
	if ei, ok := prov.(executorInvoker); ok && de != nil {
		var ierr error
		out, ierr = ei.InvokeWithExecutor(ctx, op, de, buildEngineContext{}, false)
		if ierr != nil {
			return spec.CheckOutput{}, fmt.Errorf("verb %q: %w", word, ierr)
		}
	} else {
		var ierr error
		out, ierr = prov.Invoke(ctx, op)
		if ierr != nil {
			return spec.CheckOutput{}, fmt.Errorf("verb %q: %w", word, ierr)
		}
	}
	if out == nil {
		return spec.CheckOutput{}, fmt.Errorf("verb %q: no check output", word)
	}
	co, cerr := verbCheckOutput(out.JSON)
	if cerr != nil {
		return spec.CheckOutput{}, fmt.Errorf("verb %q: decode result: %w", word, cerr)
	}
	return co, nil
}
