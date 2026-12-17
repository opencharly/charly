package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestCompileShellHookStepDefersHome relocated to candy/plugin-fleet (#55 decoupling, Batch
// A) — it asserted deploykit.CompileShellHookStep directly, zero charly coupling.

// D1: ResolveHome substitutes the token in every home-bearing field but leaves
// OpStep cmd bodies alone (those shell-expand $HOME at runtime as the deploy
// user, already correct on every venue). Idempotent.
func TestResolveHomeSubstitutesAcrossSteps(t *testing.T) {
	plan := &spec.InstallPlan{Steps: []spec.InstallStep{
		&spec.ShellHookStep{EnvVars: map[string]string{"P": "{{.Home}}/.npm-global"}, PathAdd: []string{"{{.Home}}/bin"}},
		&spec.ShellSnippetStep{Snippet: "export X={{.Home}}/y", Destination: "{{.Home}}/.bashrc", PathAppend: []string{"{{.Home}}/bin"}},
		&spec.FileStep{Dest: "{{.Home}}/.config/foo"},
		&spec.RunStep{Step: &spec.Step{Run: "echo", Command: "echo {{.Home}}"}, ResolvedUser: "root"},
	}}
	spec.ResolveHome(plan, "/home/cachy")

	sh := plan.Steps[0].(*spec.ShellHookStep)
	if sh.EnvVars["P"] != "/home/cachy/.npm-global" || sh.PathAdd[0] != "/home/cachy/bin" {
		t.Errorf("ShellHookStep not resolved: %+v", sh)
	}
	sn := plan.Steps[1].(*spec.ShellSnippetStep)
	if sn.Snippet != "export X=/home/cachy/y" || sn.Destination != "/home/cachy/.bashrc" || sn.PathAppend[0] != "/home/cachy/bin" {
		t.Errorf("ShellSnippetStep not resolved: %+v", sn)
	}
	fs := plan.Steps[2].(*spec.FileStep)
	if fs.Dest != "/home/cachy/.config/foo" {
		t.Errorf("FileStep.Dest = %q", fs.Dest)
	}
	ts := plan.Steps[3].(*spec.RunStep)
	if ts.Step.Command != "echo {{.Home}}" {
		t.Errorf("RunStep command should be untouched (runtime $HOME), got %q", ts.Step.Command)
	}

	// Idempotent: a second call (token already gone) is a no-op.
	spec.ResolveHome(plan, "/home/other")
	if sh.EnvVars["P"] != "/home/cachy/.npm-global" {
		t.Errorf("ResolveHome not idempotent: %q", sh.EnvVars["P"])
	}
}

// TestPrepareReverseState_SkipsVenueExecForApkOnlyPlan retired here (S3b): prepareReverseState
// moved to candy/plugin-fleet/deploy_target.go alongside the deploy-dispatch logic it
// belonged to — see candy/plugin-fleet/deploy_target_test.go for
// the ported test (same behavior, same guard).

// The env.d-sourcing managed block (written to the DESTINATION user's home) and the
// guest login-shell detection live in the out-of-process kit.WalkPlans finalizer
// (kit.ensureVenueManagedBlock + kit.DetectShellFromPath). Their unit tests are not here;
// kit's render_test + the check-arch-vm bed cover them
// (env.d sourced from the guest home on a live VM deploy).
