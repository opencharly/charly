package main

import (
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
