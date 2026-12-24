package main

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/spec"
)

// CheckVerbProvider is a check verb that runs in this process: it returns the result itself.
type CheckVerbProvider interface {
	Provider
	RunVerb(ctx context.Context, h *hostVerbResolver, step *spec.Step) spec.CheckResult
}

// ProvisionActor is the optional do:act half of a verb provider: it renders the
// shell that performs a state-provision verb's side-effect on the live target
// (ok=false for a verb with no act form — an action verb whose handler already
// acts, or a pure observe verb). Only the state-provision verbs (file/package/
// user/group/kernel-param/mount, plus the runtime live-act path of `service`)
// implement it; runProvisionAct resolves the verb and type-asserts ProvisionActor —
// the per-verb act switch is gone (C1b).
type ProvisionActor interface {
	RenderProvisionScript(op *spec.Step, distros []string) (string, bool)
}

// stepConstructCtx is the narrow, pre-resolved envelope TypedStepProvider.ConstructStep
// consumes — the 4 scalar fields the candy's MaterializeStep consumes, replacing a direct
// leak of the R-item typed shapes deploykit.CandyModel + *buildkit.ResolvedBox into
// this core-defined interface (the kernel/plugin boundary law: a core interface takes
// scalars, never a concrete kind's typed shape). RunAsUser is the ALREADY-RESOLVED
// user directive (deploykit.ResolveUserSpec's result) — the caller
// (hostBuildConstructStep, the "construct-step" seam handler) resolves op.RunAs
// against the image before calling ConstructStep, so no implementer
// needs the full *buildkit.ResolvedBox merely to re-derive it. Hand-written, non-wire:
// this value never crosses a process boundary (every TypedStepProvider is in-proc-only,
// builtinVerbBase.Invoke errors for out-of-proc), so it carries no CUE-sourcing debt.
type stepConstructCtx struct {
	RunAsUser  string   // deploykit.ResolveUserSpec(op.RunAs, img) result
	CandyName  string   // layer.GetName()
	PkgFormat  string   // img.Pkg
	DistroTags []string // img.Tags
}

// TypedStepProvider is a verb provider whose act is a typed install step.
type TypedStepProvider interface {
	Provider
	LowersTo() spec.StepKind
	ConstructStep(op *spec.Step, ctx stepConstructCtx) spec.InstallStep
}

// builtinVerbBase gives a check verb of this process its class, and an Invoke that is an error, because such a
// verb is called through RunVerb.
type builtinVerbBase struct{}

func (builtinVerbBase) Class() ProviderClass { return ClassVerb }
func (builtinVerbBase) Invoke(context.Context, *Operation) (*Result, error) {
	return nil, fmt.Errorf("built-in verb is in-process only (no out-of-proc Invoke)")
}
