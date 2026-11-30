package main

import (
	"context"
	"testing"

	"github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/spec"
)

// build_overlay_test.go — unit coverage for the HOST-SIDE pod-overlay build ENGINE that STAYS core
// (M4). The pod LIFECYCLE (ArtifactKey/PostApply/Start/Stop/Status/Logs/Shell/Rebuild/PostTeardown)
// moved out to candy/plugin-deploy-pod and is exercised end-to-end by the check-pod R10 bed; only
// the overlay engine + its live-input carrier remain here.

// TestOverlayHostBuilderRegistered proves the overlay build goes through the uniform F10
// hostBuilders registry: the "overlay" kind (the pod-substrate sibling of "image"/"containerfiles"/
// "cli") is registered at package-var init. The externalized pod plugin's HostBuild("overlay")
// resolves it; a missing registration fails hard. The kind must be a generic action noun, not a
// provider WORD (the F11 uniform-API gate).
func TestOverlayHostBuilderRegistered(t *testing.T) {
	if _, ok := hostBuilderFor(overlayBuilderKind); !ok {
		t.Fatalf("the %q host-builder must be registered on the F10 hostBuilders registry", overlayBuilderKind)
	}
	if universe := buildProviderWordUniverse(); universe[overlayBuilderKind] {
		t.Fatalf("hostBuilders kind %q is a provider word — the F11 uniform-API gate forbids one on this surface", overlayBuilderKind)
	}
}

// TestCliHostBuilderRegistered proves the generic "cli" host-builder (M4) is registered and is a
// generic action noun (not a provider word) — the lifecycle plugins' Start/Stop/… legs resolve it.
func TestCliHostBuilderRegistered(t *testing.T) {
	if _, ok := hostBuilderFor(cliBuilderKind); !ok {
		t.Fatalf("the %q host-builder must be registered on the F10 hostBuilders registry", cliBuilderKind)
	}
	if universe := buildProviderWordUniverse(); universe[cliBuilderKind] {
		t.Fatalf("hostBuilders kind %q is a provider word — the F11 uniform-API gate forbids one", cliBuilderKind)
	}
}

// TestOverlayBuildInputsCtxRoundTrip proves the live-input carrier: the pod lifecycle proxy threads
// the compiled plans + the nested-venue ParentExec/ParentNode on the ctx (a live executor cannot
// ride the serializable []byte OverlayBuildRequest), and the host-builder reads them back unchanged.
func TestOverlayBuildInputsCtxRoundTrip(t *testing.T) {
	if got := overlayBuildInputsFrom(context.Background()); got != nil {
		t.Fatalf("overlayBuildInputsFrom on a bare ctx = %v, want nil", got)
	}
	plans := []*spec.InstallPlan{{Candy: "marker", AddCandies: []string{"marker"}}}
	node := &spec.DeployNode{Image: "base"}
	exec := exec.ShellExecutor{}
	ctx := withOverlayBuildInputs(context.Background(), &overlayBuildInputs{plans: plans, parentExec: exec, parentNode: node})
	got := overlayBuildInputsFrom(ctx)
	if got == nil {
		t.Fatal("overlayBuildInputsFrom returned nil after withOverlayBuildInputs")
	}
	if len(got.plans) != 1 || got.plans[0].Candy != "marker" {
		t.Errorf("plans not round-tripped: %v", got.plans)
	}
	if got.parentExec == nil {
		t.Error("parentExec not round-tripped")
	}
	if got.parentNode != node {
		t.Error("parentNode not round-tripped")
	}
}

// TestParentVolumesFrom proves the nested-overlay venue translation input: the container path is
// the layer's (from the parent image label), the host path is the parent's local placement, and
// only a placement with an explicit host is translatable. The arms project the deploy-time
// policy (explicit host expanded; encrypted -> its plain mount point) with spec primitives,
// because core may not import the sdk/deploykit resolver.
func TestParentVolumesFrom(t *testing.T) {
	label := []spec.VolumeMount{
		{VolumeName: "project", ContainerPath: "/workspace"},
		{VolumeName: "secrets", ContainerPath: "/run/secrets"},
		{VolumeName: "models", ContainerPath: "/models", Sharing: "shared"},
	}
	explicit := []spec.DeployVolume{
		{Name: "project", Type: "bind", Host: "/home/u/repo"},
		{Name: "secrets", Type: "encrypted", Host: "/srv/enc"},
		{Name: "models", Type: "bind", Host: "/srv/models"},
		{Name: "undeclared", Type: "bind", Host: "/srv/other"},
	}
	got := parentVolumesFrom(label, explicit)
	want := map[string]string{
		"/home/u/repo":   "/workspace",
		"/srv/enc/plain": "/run/secrets",
		"/srv/models":    "/models",
	}
	if len(got) != len(want) {
		t.Fatalf("parent volumes = %+v, want %d entries", got, len(want))
	}
	for _, pv := range got {
		if want[pv.Host] != pv.ContainerPath {
			t.Errorf("parent volume %+v not in %v", pv, want)
		}
	}
	if got := parentVolumesFrom(label, []spec.DeployVolume{{Name: "project", Type: "bind"}}); len(got) != 0 {
		t.Errorf("a default bind path must not translate to a guess: %+v", got)
	}
}

// TestParentVolumesGuards covers the arms TestParentVolumesFrom cannot reach without an engine:
// no volumes, and a parent node that cannot be resolved (nil / no image). Each must yield no
// parent volumes, never a guess.
func TestParentVolumesGuards(t *testing.T) {
	if got := parentVolumesFrom(nil, nil); got != nil {
		t.Errorf("no volumes must yield no parent volumes: %+v", got)
	}
	if got := resolveParentVolumes(nil); got != nil {
		t.Errorf("resolveParentVolumes(nil) = %+v, want nil", got)
	}
	if got := resolveParentVolumes(&spec.DeployNode{}); got != nil {
		t.Errorf("a parent without an image must yield nothing: %+v", got)
	}
	if got := resolveParentVolumes(&spec.DeployNode{Image: "base"}); got != nil {
		t.Errorf("a parent with no volume placements must yield nothing: %+v", got)
	}
}
