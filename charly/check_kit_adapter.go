package main

import (
	"github.com/opencharly/spec/checkstep"

	"github.com/opencharly/spec/spec"
)

// kitVerbAdapter wraps a COMPILED-IN host-coupled verb candy's checkstep.CheckVerbProvider
// as a package-main CheckVerbProvider, so runOne dispatches it through the SAME
// providerRegistry path as an typed builtin verb. It passes the live check context
// (hostCheckContext over the *hostVerbResolver) as a spec.CheckContext and converts the
// returned kit.Result back to a CheckResult (stamping Op + Verb). It embeds
// builtinVerbBase for Class()=ClassVerb + the in-proc-only Invoke stub — a kit verb is
// in-process only (RunVerb needs the live host context, which cannot cross a process
// boundary).
type kitVerbAdapter struct {
	builtinVerbBase
	kv spec.CheckVerbProvider
}

func (a kitVerbAdapter) Reserved() string { return a.kv.Reserved() }

// kitVerbActAdapter is the kitVerbAdapter variant for a host-coupled verb candy whose
// checkstep.CheckVerbProvider ALSO implements checkstep.ProvisionActor — a MULTI-ROLE state-provision
// verb (a check: probe AND a run:/build-act shell renderer). It adds the package-main
// ProvisionActor role, delegating RenderProvisionScript to the kit verb. A pure check verb
// stays a plain kitVerbAdapter, so it is NOT mis-resolved as a ProvisionActor by the act
// dispatch (resolveProvisionScript's type-assert); registerCompiledCheckVerb picks this
// variant only when the candy implements checkstep.ProvisionActor.
type kitVerbActAdapter struct {
	kitVerbAdapter
	pa checkstep.ProvisionActor
}

func (a kitVerbActAdapter) RenderProvisionScript(op *spec.Step, distros []string) (string, bool) {
	return a.pa.RenderProvisionScript(op, distros)
}

// kitVerbActStepAdapter is the variant for a host-coupled verb candy whose kit verb ALSO
// implements checkstep.StepProvider — a TYPED-STEP state-provision verb (service/package) whose
// build/deploy act lowers into a typed InstallStep, not a shell. It adds the package-main
// TypedStepProvider role (LowersTo + ConstructStep) and DELEGATES both halves to the candy:
// LowersTo returns the candy's StepKind() (the internal IR spec.StepKind), and ConstructStep
// calls the candy's MaterializeStep(op, the four ctx scalars) — so core holds NO per-kind
// switch (the kernel/plugin boundary law: a kind switch in core is an incomplete seam). The
// load-bearing Reverse() stays on the step the candy builds (package main owns the reversal
// timeline). Embeds kitVerbActAdapter (service/package are also ProvisionActors — the runtime
// act-shell half).
type kitVerbActStepAdapter struct {
	kitVerbActAdapter
	sp checkstep.StepProvider
}

func (a kitVerbActStepAdapter) LowersTo() spec.StepKind {
	return a.sp.StepKind()
}

func (a kitVerbActStepAdapter) ConstructStep(op *spec.Step, ctx stepConstructCtx) spec.InstallStep {
	return a.sp.MaterializeStep(op, ctx.RunAsUser, ctx.CandyName, ctx.PkgFormat, ctx.DistroTags)
}
