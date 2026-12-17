package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// TestCandyRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) — it asserted
// deploykit.CandyRef directly, zero charly dep.

// TestPickCandyVersion relocated to candy/plugin-loader (#55 decoupling; Batch A executed this
// move on Batch C's behalf per the cross-batch file-ownership matrix) — it asserted
// loaderkit.PickCandyVersion directly, zero charly dep.

// TestStripVersion / TestBareRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) —
// they asserted deploykit.StripVersion/BareRef directly, zero charly dep.

func TestParseRemoteRef(t *testing.T) {
	tests := []struct {
		ref      string
		wantRepo string
		wantSub  string
		wantName string
		wantVer  string
	}{
		{"@github.com/org/repo/layers/cuda:v1.0.0", "github.com/org/repo", "layers/cuda", "cuda", "v1.0.0"},
		{"@github.com/org/repo/layers/image:main", "github.com/org/repo", "layers/image", "image", "main"},
		{"@github.com/org/repo/layers/name", "github.com/org/repo", "layers/name", "name", ""},
		{"@github.com/org/repo/image", "github.com/org/repo", "image", "image", ""},
		{"pixi", "", "", "pixi", ""},
	}

	for _, tt := range tests {
		got := spec.ParseRemoteRef(tt.ref)
		if got.RepoPath != tt.wantRepo || got.SubPath != tt.wantSub || got.Name != tt.wantName || got.Version != tt.wantVer {
			t.Errorf("ParseRemoteRef(%q) = {Repo: %q, SubPath: %q, Name: %q, Version: %q}, want {%q, %q, %q, %q}",
				tt.ref, got.RepoPath, got.SubPath, got.Name, got.Version, tt.wantRepo, tt.wantSub, tt.wantName, tt.wantVer)
		}
		if got.Raw != tt.ref {
			t.Errorf("ParseRemoteRef(%q).Raw = %q", tt.ref, got.Raw)
		}
	}
}

// TestIsRemoteCandyRef relocated to candy/plugin-fleet (#55 decoupling, Batch A) — it
// asserted deploykit.IsRemoteCandyRef directly, zero charly dep.

func TestIsRemoteImageRef(t *testing.T) {
	tests := []struct {
		ref  string
		want bool
	}{
		{"ollama", false},
		{"@github.com/org/repo/image", true},
		{"@github.com/org/repo/box:v1.0.0", true},
		{"github.com/org/repo/image", false}, // no @ prefix
	}

	for _, tt := range tests {
		got := spec.IsRemoteImageRef(tt.ref)
		if got != tt.want {
			t.Errorf("IsRemoteImageRef(%q) = %v, want %v", tt.ref, got, tt.want)
		}
	}
}

func TestScanRemoteCandies(t *testing.T) {
	dir := t.TempDir()
	candiesDir := filepath.Join(dir, "candy")
	if err := os.MkdirAll(filepath.Join(candiesDir, "cuda"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(candiesDir, "python-ml"), 0755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(candiesDir, "cuda", "charly.yml"), []byte("cuda:\n  description: CUDA toolkit\n  package: [cuda-toolkit]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candiesDir, "python-ml", "charly.yml"), []byte("python-ml:\n  description: Python ML layer\n  require: [cuda]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candiesDir, "python-ml", "pixi.toml"), []byte("[project]\nname = \"python-ml\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	wantRefs := map[string]bool{
		"github.com/opencharly/ml-layers/candy/cuda":      true,
		"github.com/opencharly/ml-layers/candy/python-ml": true,
	}
	layers, err := requireCandyScanner().ScanRemoteCandy(dir, "github.com/opencharly/ml-layers", wantRefs, parseCandyYAML)
	if err != nil {
		t.Fatalf("ScanRemoteCandy() error = %v", err)
	}

	if len(layers) != 2 {
		t.Fatalf("len(layers) = %d, want 2", len(layers))
	}

	cuda, ok := layers["github.com/opencharly/ml-layers/candy/cuda"]
	if !ok {
		t.Fatal("cuda candy not found")
	}
	if !cuda.View.Remote {
		t.Error("cuda should be remote")
	}
	if cuda.View.RepoPath != "github.com/opencharly/ml-layers" {
		t.Errorf("cuda.RepoPath = %q", cuda.View.RepoPath)
	}
	if cuda.View.Name != "cuda" {
		t.Errorf("cuda.Name = %q, want %q", cuda.View.Name, "cuda")
	}
	if cuda.View.SubPathPrefix != "candy/" {
		t.Errorf("cuda.SubPathPrefix = %q, want %q", cuda.View.SubPathPrefix, "candy/")
	}

	pyml := layers["github.com/opencharly/ml-layers/candy/python-ml"]
	if !testCandy(pyml.View.Name, pyml.Model, pyml.View).HasFile("pixi.toml") {
		t.Error("python-ml should have pixi.toml")
	}
	// A remote candy's plain-name sibling dep is qualified at scan time to the
	// sibling's fully-qualified map key, so the dependency graph resolves it
	// against the cuda candy fetched from the same repo (keyed identically).
	wantDep := "github.com/opencharly/ml-layers/candy/cuda"
	if len(pyml.Refs.Require) != 1 || pyml.Refs.Require[0].Bare() != wantDep {
		t.Errorf("python-ml.Require = %v, want [%s]", pyml.Refs.Require, wantDep)
	}
	// CandyRef.Raw preserves the original short-name form for transitive fetch,
	// while .Bare() yields the qualified sibling key the graph resolves on.
	if pyml.Refs.Require[0].Raw != "cuda" {
		t.Errorf("python-ml.Require[0].Raw = %q, want cuda", pyml.Refs.Require[0].Raw)
	}
}

func TestScanAllCandiesNoRemote(t *testing.T) {
	proj, err := loadProject("testdata")
	if err != nil {
		t.Fatalf("loadProject() error = %v", err)
	}
	layers, err := proj.scanCandies(nil, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("scanCandies() error = %v", err)
	}

	localCandies, err := ScanCandy("testdata")
	if err != nil {
		t.Fatalf("ScanCandy() error = %v", err)
	}

	if len(layers) != len(localCandies) {
		t.Errorf("len(layers) = %d, want %d", len(layers), len(localCandies))
	}
}

func TestCollectRemoteRefs(t *testing.T) {
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"myapp": {
				Require: []string{
					"pixi",
					"@github.com/opencharly/ml-layers/candy/cuda:v1.0.0",
				},
			},
		}),
	}
	// MARKER (W9 follow-up batch #59, the original "remote-Require accessor"
	// item): "my-layer"'s Require fixture below carries the FULL "@repo:vTag" pinned
	// string in a CandyView.Require wire-form field — a real scan+finalize (FinalizeCandyRefs)
	// never produces this; it always bare-strings Require/IncludedCandy before a CandyReader
	// is wrapped. (That same bare-stringing is what makes a scan-derived and an envelope-derived
	// candy set byte-equivalent inputs to candy/plugin-box's validateRemoteCandies.) This test
	// therefore does NOT exercise that rule's real
	// production input and is a false positive for the regression that gap describes
	// (verified LATENT/unreachable in this repo today, not a reason to leave this
	// misrepresenting green). Batch #59 reworks this fixture to go through a real
	// ScanCandy()/loaderkit.FinalizeScannedCandies() round-trip instead of hand-building CandyView.
	layers := map[string]spec.CandyReader{
		"pixi": testCandy("pixi", spec.CandyModel{}, spec.CandyView{}),
		"my-layer": testCandy("my-layer", spec.CandyModel{}, spec.CandyView{Require: []string{
			"@github.com/myorg/service-layers/layers/svc:v2.0.0",
		}}),
	}

	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("CollectRemoteRefs() error = %v", err)
	}
	if len(downloads) != 2 {
		t.Fatalf("len(downloads) = %d, want 2", len(downloads))
	}
	// Check that both repos are present
	found := make(map[string]string)
	for _, dl := range downloads {
		found[dl.RepoPath] = dl.Version
	}
	if found["github.com/opencharly/ml-layers"] != "v1.0.0" {
		t.Errorf("ml-layers version = %q, want %q", found["github.com/opencharly/ml-layers"], "v1.0.0")
	}
	if found["github.com/myorg/service-layers"] != "v2.0.0" {
		t.Errorf("service-layers version = %q, want %q", found["github.com/myorg/service-layers"], "v2.0.0")
	}
}

// TestCollectRemoteRefsOptsExtraCandyRefs proves a deploy's add_candy: candy ref
// (passed via spec.ResolveOpts.ExtraCandyRefs) is collected EVEN WHEN no image references
// it — the regression guard for the bed-composition enabler: box/arch's check-arch-vm
// add_candy's the out-of-tree plugin-spice candy with NO candy in the image closure
// requiring it, so without ExtraCandyRefs the plugin would never enter the candy scan
// and the bed's `spice:` checks would fail as an unknown verb. A PINNED ref is used so
// no default-branch git query (network) runs.
func TestCollectRemoteRefsOptsExtraCandyRefs(t *testing.T) {
	// An image config that references NOTHING remote — proves the add_candy ref is
	// collected via ExtraCandyRefs, not via any image-closure edge.
	cfg := &spec.Config{Box: boxMapOf(map[string]spec.BoxConfig{"arch": {Require: []string{"pixi"}}})}
	layers := map[string]spec.CandyReader{"pixi": testCandy("pixi", spec.CandyModel{}, spec.CandyView{})}

	pluginRef := "@github.com/opencharly/charly/candy/plugin-spice:v2026.174.0425"
	// Typed refs carrying a REAL box scope, the way a deploy's add_candy refs are tagged
	// (spec.ScopedExtraCandyRefs) — never a constant label (#739).
	opts := spec.ResolveOpts{ExtraCandyRefs: spec.ScopedExtraCandyRefs(spec.BoxScope("check-group"), pluginRef)}
	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, opts)
	if err != nil {
		t.Fatalf("CollectRemoteRefsOpts() error = %v", err)
	}
	var got *spec.RemoteDownload
	for i := range downloads {
		if downloads[i].RepoPath == "github.com/opencharly/charly" {
			got = &downloads[i]
		}
	}
	if got == nil {
		t.Fatalf("ExtraCandyRefs add_candy plugin ref was NOT collected; downloads=%+v", downloads)
	}
	if got.Version != "v2026.174.0425" {
		t.Errorf("plugin-spice download version = %q, want %q", got.Version, "v2026.174.0425")
	}
	if !slices.Contains(got.Refs, spec.BareCandyRef(pluginRef)) {
		t.Errorf("plugin-spice download refs = %v, want to contain %q", got.Refs, spec.BareCandyRef(pluginRef))
	}

	// A LOCAL ExtraCandyRef is a no-op (already covered by ScanCandy): collecting it
	// adds no remote download.
	localOnly, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{ExtraCandyRefs: spec.ScopedExtraCandyRefs(spec.BoxScope("check-group"), "plugin-spice")})
	if err != nil {
		t.Fatalf("CollectRemoteRefsOpts(local extra) error = %v", err)
	}
	if len(localOnly) != 0 {
		t.Errorf("local ExtraCandyRef produced %d downloads, want 0", len(localOnly))
	}
}

// TestCollectRemoteRefsOptsRequestedBoxes is the regression guard for task #17 (root-scope `box
// generate fedora.check-pod` failing "unknown candy github.com/opencharly/charly/candy/
// check-base-layer"): a namespace-qualified on-demand target (`fedora.check-pod`, mirroring the
// real box/fedora namespace whose boxes are ALL remote @github back-refs into this very repo) that
// is NOT reachable as a base/builder of any ROOT-owned image must still have its own remote candy
// refs collected when it is passed as opts.RequestedBoxes — otherwise the fetch step silently skips
// it and the later candy-order resolve fails "unknown candy" for a ref that was never fetched.
func TestCollectRemoteRefsOptsRequestedBoxes(t *testing.T) {
	fedoraCfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"check-pod": {
				From: "quay.io/fedora/fedora-minimal:43",
				Require: []string{
					"@github.com/opencharly/charly/candy/check-base-layer:v2026.201.0706",
				},
			},
		}),
	}
	// The root project has its OWN image (unrelated to fedora.check-pod — no base/builder edge
	// reaches the fedora namespace at all), plus the fedora namespace import.
	cfg := &spec.Config{
		Box:        boxMapOf(map[string]spec.BoxConfig{"myapp": {Require: []string{"pixi"}}}),
		Namespaces: map[string]*spec.Config{"fedora": fedoraCfg},
	}
	layers := map[string]spec.CandyReader{"pixi": testCandy("pixi", spec.CandyModel{}, spec.CandyView{})}

	t.Run("unreachable namespaced target is NOT collected without RequestedBoxes", func(t *testing.T) {
		downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
		if err != nil {
			t.Fatalf("CollectRemoteRefsOpts() error = %v", err)
		}
		for _, dl := range downloads {
			if dl.RepoPath == "github.com/opencharly/charly" {
				t.Fatalf("fedora.check-pod's remote candy ref was collected WITHOUT opts.RequestedBoxes (pre-fix behavior expected here); downloads=%+v", downloads)
			}
		}
	})

	t.Run("explicitly requested namespaced target IS collected", func(t *testing.T) {
		downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{RequestedBoxes: []string{"fedora.check-pod"}})
		if err != nil {
			t.Fatalf("CollectRemoteRefsOpts() error = %v", err)
		}
		var got *spec.RemoteDownload
		for i := range downloads {
			if downloads[i].RepoPath == "github.com/opencharly/charly" {
				got = &downloads[i]
			}
		}
		if got == nil {
			t.Fatalf("fedora.check-pod's remote candy ref was NOT collected even with opts.RequestedBoxes; downloads=%+v", downloads)
		}
		if got.Version != "v2026.201.0706" {
			t.Errorf("check-base-layer download version = %q, want %q", got.Version, "v2026.201.0706")
		}
		wantRef := "github.com/opencharly/charly/candy/check-base-layer"
		if !slices.Contains(got.Refs, wantRef) {
			t.Errorf("check-base-layer download refs = %v, want to contain %q", got.Refs, wantRef)
		}
	})
}

// stubLocalKind resolves a kind:local template body to the spec.ResolvedLocal it already holds,
// standing in for candy/plugin-substrate's resolve row when no project plugin is connected.
type stubLocalKind struct{}

func (stubLocalKind) Reserved() string     { return "local" }
func (stubLocalKind) Class() ProviderClass { return ClassKind }
func (stubLocalKind) Invoke(_ context.Context, op *Operation) (*Result, error) {
	var req spec.SubstrateTemplateResolveRequest
	if err := json.Unmarshal(op.Params, &req); err != nil {
		return nil, err
	}
	var resolved spec.ResolvedLocal
	if req.Local != nil {
		if err := json.Unmarshal(req.Local.Local, &resolved); err != nil {
			return nil, err
		}
	}
	out, err := json.Marshal(spec.LocalResolveReply{Resolved: &resolved})
	if err != nil {
		return nil, err
	}
	return &Result{JSON: out}, nil
}

func TestCollectRemoteRefsLocalTemplate(t *testing.T) {
	// kind:local template candy: lists must feed the same remote-ref collection
	// path as image candy: lists (regression guard for the 2026-05 CachyOS
	// migration, where the charly-cachyos kind:local template composes 30 remote
	// @-ref candies — previously invisible to CollectRemoteRefs).
	t.Cleanup(snapshotProviderState())
	if err := providerRegistry.register(stubLocalKind{}, "test:stublocalkind"); err != nil {
		t.Fatal(err)
	}
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"myapp": {
				Require: []string{
					"@github.com/opencharly/charly/layers/pixi:v1.0.0",
				},
			},
		}),
		Local: rawTemplateMap(map[string]*spec.ResolvedLocal{
			"workstation": {
				Candy: []string{
					"@github.com/opencharly/charly/layers/nvidia:v1.0.0",
					"@github.com/myorg/extra-layers/layers/svc:v2.0.0",
				},
			},
		}),
	}
	layers := map[string]spec.CandyReader{}

	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("CollectRemoteRefs() error = %v", err)
	}
	found := make(map[string]string)
	for _, dl := range downloads {
		found[dl.RepoPath] = dl.Version
	}
	// The image ref and the kind:local template ref share a repo at the same
	// version → one download for charly, one for the extra repo.
	if found["github.com/opencharly/charly"] != "v1.0.0" {
		t.Errorf("charly version = %q, want %q", found["github.com/opencharly/charly"], "v1.0.0")
	}
	if found["github.com/myorg/extra-layers"] != "v2.0.0" {
		t.Errorf("extra-layers version = %q, want %q (kind:local template ref not collected)", found["github.com/myorg/extra-layers"], "v2.0.0")
	}
}

func TestCollectRemoteRefsOptsIncludeDisabled(t *testing.T) {
	// A disabled image's remote candy refs must be collected when a
	// `--include-disabled <name>` build scopes IncludeDisabled to that image —
	// so the FETCH set (CollectRemoteRefsOpts) stays in lockstep with the
	// RESOLVE set (ResolveAllBox/GlobalCandyOrder). Regression guard for the
	// 2026-05 deb-family split: no enabled debian image references `pixi`, so a
	// disabled `debian-builder --include-disabled` would otherwise hit
	// "unknown layer .../pixi" in computing global candy order.
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"debian-builder": {
				Enabled: new(false),
				Require: []string{
					"@github.com/opencharly/charly/layers/pixi:v1.0.0",
				},
			},
		}),
	}
	layers := map[string]spec.CandyReader{}

	// Default opts (enabled-only) → the disabled image is skipped, no downloads.
	if dls, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{}); err != nil {
		t.Fatalf("CollectRemoteRefs() error = %v", err)
	} else if len(dls) != 0 {
		t.Fatalf("default opts: len(downloads) = %d, want 0 (disabled image skipped)", len(dls))
	}

	// Scoped --include-disabled debian-builder → the ref IS collected.
	opts := spec.ResolveOpts{IncludeDisabled: true, IncludeDisabledNames: map[string]bool{"debian-builder": true}}
	dls, err := coreCollectRemoteRefsOpts(cfg, layers, opts)
	if err != nil {
		t.Fatalf("CollectRemoteRefsOpts() error = %v", err)
	}
	found := make(map[string]string)
	for _, dl := range dls {
		found[dl.RepoPath] = dl.Version
	}
	if found["github.com/opencharly/charly"] != "v1.0.0" {
		t.Errorf("scoped include-disabled: charly version = %q, want %q (disabled image's remote layer not collected)", found["github.com/opencharly/charly"], "v1.0.0")
	}

	// A DIFFERENT disabled image must stay filtered under the scoped opts.
	cfg.SetBox("other-disabled", spec.BoxConfig{
		Enabled: new(false),
		Require: []string{"@github.com/myorg/other/layers/x:v3.0.0"},
	})
	dls2, err := coreCollectRemoteRefsOpts(cfg, layers, opts)
	if err != nil {
		t.Fatalf("CollectRemoteRefsOpts() error = %v", err)
	}
	for _, dl := range dls2 {
		if dl.RepoPath == "github.com/myorg/other" {
			t.Errorf("scoped opts leaked an unscoped disabled image's refs: %s", dl.RepoPath)
		}
	}
}

func TestCollectRemoteRefsBuilderTransitiveCandies(t *testing.T) {
	// An image whose builder map names a NAMESPACED builder must still have that builder's
	// transitive candies fetched — collectBox follows the EFFECTIVE builder edge
	// (effectiveBuilderForBox → resolveEffectiveBuilder). Regression guard for the bazzite/aurora
	// "unknown layer .../rpmfusion" under-collection: the builder's candy lives in a DISTINCT repo,
	// so it appears in downloads ONLY if the builder edge was actually followed.
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"bazzite": {
				From:       "ghcr.io/ublue-os/bazzite:stable", // external base
				Require:    []string{"@github.com/opencharly/charly/layers/foo:v1.0.0"},
				Build_with: map[string]spec.Ref{"pixi": "charly.fedora-builder"},
			},
		}),
		Namespaces: map[string]*spec.Config{
			"charly": {
				Box: boxMapOf(map[string]spec.BoxConfig{
					"fedora-builder": {
						From:    "quay.io/fedora/fedora:43",
						Require: []string{"@github.com/buildorg/build-layers/layers/rpmfusion:v1.0.0"},
					},
				}),
			},
		},
	}
	layers := map[string]spec.CandyReader{}

	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("CollectRemoteRefs() error = %v", err)
	}
	found := make(map[string]string)
	for _, dl := range downloads {
		found[dl.RepoPath] = dl.Version
	}
	// Sanity: the image's own candy repo is always collected.
	if found["github.com/opencharly/charly"] != "v1.0.0" {
		t.Errorf("image's own layer not collected: charly = %q", found["github.com/opencharly/charly"])
	}
	// charly.fedora-builder is built as an intermediate, so its transitive candy's repo MUST be
	// collected, or generate fails with "unknown layer".
	if found["github.com/buildorg/build-layers"] != "v1.0.0" {
		t.Errorf("the builder's transitive layer not collected: build-layers = %q, want %q "+
			"(builder edge not followed?)",
			found["github.com/buildorg/build-layers"], "v1.0.0")
	}
}

func TestCollectRemoteRefsSameCandyBothTagsCollected(t *testing.T) {
	// Same bare ref at two git tags: collection now emits BOTH (the git tag is
	// only the FETCH coordinate). Per-entity-version arbitration (newest-wins,
	// or no-warning when the candy's own version: matches) happens AFTER fetch in
	// loaderkit.PickCandyVersion — see candy/plugin-loader's TestPickCandyVersion
	// (#55 decoupling, Batch A). Collection's job is just to fetch every distinct
	// (repo, git-tag).
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"myapp": {
				Require: []string{
					"@github.com/org/repo/layers/cuda:v2.0.0",
				},
			},
		}),
	}
	layers := map[string]spec.CandyReader{
		"local": testCandy("local", spec.CandyModel{Version: "2026.001.0001"}, spec.CandyView{Require: []string{
			"@github.com/org/repo/layers/cuda:v1.0.0",
		}}),
	}

	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("CollectRemoteRefs() unexpected error: %v", err)
	}
	cudaVers := map[string]bool{}
	for _, dl := range downloads {
		for _, ref := range dl.Refs {
			if ref == "github.com/org/repo/layers/cuda" {
				cudaVers[dl.Version] = true
			}
		}
	}
	if !cudaVers["v1.0.0"] || !cudaVers["v2.0.0"] || len(cudaVers) != 2 {
		t.Errorf("cuda fetch coordinates = %v, want both [v1.0.0 v2.0.0] collected", cudaVers)
	}
}

func TestCollectRemoteRefsDifferentCandiesSameRepo(t *testing.T) {
	// Different candies from same repo at different versions should be OK
	cfg := &spec.Config{
		Box: boxMapOf(map[string]spec.BoxConfig{
			"myapp": {
				Require: []string{
					"@github.com/org/repo/layers/cuda:v1.0.0",
					"@github.com/org/repo/layers/python:v2.0.0",
				},
			},
		}),
	}
	layers := map[string]spec.CandyReader{}

	downloads, err := coreCollectRemoteRefsOpts(cfg, layers, spec.ResolveOpts{})
	if err != nil {
		t.Fatalf("CollectRemoteRefs() unexpected error: %v", err)
	}
	// Should have 2 downloads (same repo, different versions)
	if len(downloads) != 2 {
		t.Fatalf("len(downloads) = %d, want 2", len(downloads))
	}
}

// TestCandyCopySource was relocated to sdk/deploykit/candy_stage_test.go (K3,
// Bucket-1 dissolution): the dead charly.Generator.candyCopySource wrapper this
// test exercised is gone — deploykit.Generator.CandyCopySource is the live
// production path (candy/plugin-deploy-pod/overlay.go reaches it directly), and
// the sdk-side test now covers it against that Generator directly.

// TestRepoOverrideDir (the CHARLY_REPO_OVERRIDE parser: exact + short-form match, miss,
// multi-pair, and the loud-failure cases) moved to sdk/loaderkit/refs_collect_test.go (K1 unit 4)
// — repoOverrideDir itself relocated there.

// TestEnsureRepoDownloaded_Override proves the override short-circuits the cache
// + remote fetch entirely (offline: no network, ignores the :vTAG version) and
// never migrates the dev's live tree.
func TestEnsureRepoDownloaded_Override(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proc.RepoOverrideEnv, "github.com/foo/bar="+dir)
	got, err := coreEnsureRepoDownloaded("github.com/foo/bar", "v9999.1.1")
	if err != nil {
		t.Fatalf("override should resolve offline, got err: %v", err)
	}
	if got != dir {
		t.Fatalf("want override dir %q, got %q", dir, got)
	}
}
