package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/opencharly/spec/spec"
)

// checkrun_act.go — the runtime do:act execution path.
//
// runOne dispatches by the op's resolved do-mode (Op.EffectiveDo, stamped from
// the enclosing Step keyword):
//
//   - do: assert (check:) → the run<Verb> probe handlers (the default).
//   - do: act    (run:)   → for a STATE-PROVISION verb (file/package/service/
//                   user/group/kernel-param/mount) render the create/configure
//                   command and run it via the executor. ACTION verbs
//                   (command/http/dbus/cdp/wl/vnc/mcp/kubernetes/spice/
//                   libvirt/record/kill) already perform their side-effect in
//                   their own handler, so do:act there reuses that handler.
//
// The state-provision renderers are the do:act half of each verb provider — a
// ProvisionActor method (verb_builtins.go types). runProvisionAct resolves the
// verb through the registry and type-asserts ProvisionActor.
//
// Agent steps (agent-run:/agent-check:) never reach runOne — they route to the
// grader. Runtime act ops are NOT auto-reversed
// (no ledger entry) — the author reverses them with a teardown run: step.

// resolveProvisionScript resolves the state-provision verb of an op to its ProvisionActor and renders the shell of
// the act, so a verb provisions alike in a running deployment, in an image and at deploy.
// ok=false when the provider is no ProvisionActor (an action verb whose handler already acts, or a verb that only
// observes): the runtime then dispatches as usual, and an emit caller makes it an error.
func resolveProvisionScript(op *spec.Step, distros []string) (string, bool) {
	word := op.Verb
	prov, ok := providerRegistry.ResolveVerb(word)
	if !ok {
		return "", false
	}
	actor, ok := prov.(ProvisionActor)
	if !ok {
		return "", false
	}
	return actor.RenderProvisionScript(op, distros)
}

// runProvisionAct executes a state-provision verb's create/configure command
// and reports pass on a zero exit. Returns ok=false when the verb has no
// provision renderer (an action verb whose handler already acts, or a pure
// observe verb) so the caller falls through to the normal dispatch. Resolution
// (incl. the `plugin:` indirection) is the shared resolveProvisionScript.
func (h *hostVerbResolver) runProvisionAct(ctx context.Context, c *spec.Step, verb string) (spec.CheckResult, bool) {
	script, ok := resolveProvisionScript(c, h.cc.Distros())
	if !ok {
		return spec.CheckResult{}, false
	}
	if h.cc.Mode() == spec.CheckModeBox {
		return skipf(c, "do: act not meaningful under charly check box (no running target)"), true
	}
	_, stderr, exit, err := h.cc.Exec().RunCapture(ctx, spec.WrapContainerCommand(script))
	if err != nil {
		return failf(c, "act %s: execution error: %v", verb, err), true
	}
	if exit != 0 {
		return failf(c, "act %s: exit %d: %s", verb, exit, strings.TrimSpace(stderr)), true
	}
	return passf(c, fmt.Sprintf("act %s: applied", verb)), true
}

// The do:act renderers — the ProvisionActor half of each state-provision verb
// provider — live with their providers in their plugins
// (candy/plugin-package, candy/plugin-service, candy/plugin-file, candy/plugin-user,
// candy/plugin-unix-group, candy/plugin-kernel-param, candy/plugin-mount, each implementing
// kit.ProvisionActor with a candy-private matcher codec). Each decodes
// plugin_input rather than the removed
// Op.File/Exists/Owner/GroupOf/Filetype/Contains/Sha256 (mode + content stay SHARED #Op
// modifiers the file act reads off the step Op) / Op.Package/Installed/Versions/PackageMap
// / Op.Service/Running/Enabled / Op.User/UID/Home/Shell / Op.UnixGroup/GID /
// Op.KernelParam/Value / Op.Mount/MountSource/Filesystem/Opts fields. `package`'s and
// `service`'s RenderProvisionScript are the RUNTIME/box-build live-act path (a
// `run: {plugin: package}` / `run: {plugin: service}` step the check Runner executes,
// plus the box-build emitTasks `case "plugin"` seam) — their build/deploy install timeline
// lowers into a TYPED SystemPackagesStep / ServicePackagedStep via the TypedStepProvider
// (hostBuildConstructStep, the "construct-step" seam handler), NOT this shell.
