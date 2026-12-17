package main

import (
	"context"
	"testing"

	"github.com/opencharly/spec/checkstep"
	"github.com/opencharly/spec/spec"
)

// One verb produces an observation; the core adapter retains its result and step identity.
type fakeCaptureVerb struct{ stdout string }

var _ spec.CheckVerbProvider = fakeCaptureVerb{}

func (f fakeCaptureVerb) Reserved() string { return "captureprobe" }
func (f fakeCaptureVerb) RunVerb(_ context.Context, _ spec.CheckContext, _ *spec.Step) spec.CheckOutput {
	return spec.CheckOutput{ExitStatus: 0, Stdout: f.stdout}
}

func TestKitVerbAdapterCarriesCapturedValue(t *testing.T) {
	a := kitVerbAdapter{kv: fakeCaptureVerb{stdout: "TASK-SMOKE-OK\n"}}
	step := &spec.Step{Check: "task output", Verb: "captureprobe"}
	got := a.RunVerb(context.Background(), nil, step)
	if got.CapturedValue != "TASK-SMOKE-OK" || got.Step != step || got.Verb != "captureprobe" || got.Status != spec.StatusPass || got.Message != "" {
		t.Fatalf("adapter lost the observation or changed verdict semantics: %#v", got)
	}
}

func TestCheckResultFromVerbKeepsACapturelessVerdictEmpty(t *testing.T) {
	step := &spec.Step{Check: "command result", Verb: "command"}
	got := checkResultFromVerb(step, "command", spec.CheckOutput{ExitStatus: 1, Stderr: "exit=1"})
	if got.CapturedValue != "" || got.Step != step || got.Verb != "command" || got.Status != spec.StatusFail || got.Message != "exit=1" {
		t.Fatalf("conversion dropped or altered an observation field: %#v", got)
	}
}

type fakeStepProvider struct {
	kind spec.StepKind
	step spec.InstallStep

	gotStep                       *spec.Step
	gotRunAs, gotCandy, gotFormat string
	gotTags                       []string
}

var _ checkstep.StepProvider = (*fakeStepProvider)(nil)

func (f *fakeStepProvider) StepKind() spec.StepKind { return f.kind }
func (f *fakeStepProvider) MaterializeStep(step *spec.Step, runAsUser, candyName, pkgFormat string, distroTags []string) spec.InstallStep {
	f.gotStep, f.gotRunAs, f.gotCandy, f.gotFormat, f.gotTags = step, runAsUser, candyName, pkgFormat, distroTags
	return f.step
}

// The core adapter forwards the typed step and its resolved context to the owning provider.
func TestKitVerbActStepAdapterDelegates(t *testing.T) {
	want := &spec.SystemPackagesStep{Format: "rpm", Phase: spec.PhaseInstall, Packages: []string{"bash"}}
	f := &fakeStepProvider{kind: spec.StepKindSystemPackages, step: want}
	a := kitVerbActStepAdapter{sp: f}
	if got := a.LowersTo(); got != spec.StepKindSystemPackages {
		t.Fatalf("LowersTo=%v, want %v", got, spec.StepKindSystemPackages)
	}
	step := &spec.Step{Run: "install package", Verb: "package", Input: map[string]any{"package": "bash"}}
	got := a.ConstructStep(step, stepConstructCtx{RunAsUser: "1000", CandyName: "net", PkgFormat: "rpm", DistroTags: []string{"fedora:43", "fedora"}})
	if got != want {
		t.Fatalf("ConstructStep=%#v, want provider's materialized step", got)
	}
	if f.gotStep != step || f.gotRunAs != "1000" || f.gotCandy != "net" || f.gotFormat != "rpm" ||
		len(f.gotTags) != 2 || f.gotTags[0] != "fedora:43" || f.gotTags[1] != "fedora" {
		t.Fatalf("provider did not receive the exact typed step and context: %#v", f)
	}
}
