package main

import (
	"strings"
	"testing"
)

// TestResolveImageRefForEnsure_FullRef — fully-qualified registry refs pass through unchanged.
func TestResolveImageRefForEnsure_FullRef(t *testing.T) {
	ref, err := resolveImageRefForEnsure("ghcr.io/opencharly/check-target:2026.124.1253", nil, "")
	if err != nil {
		t.Fatalf("full ref err: %v", err)
	}
	if ref != "ghcr.io/opencharly/check-target:2026.124.1253" {
		t.Errorf("full ref should pass through, got %q", ref)
	}
}

// TestResolveImageRefForEnsure_ShortNameRequiresCfg — short names without a *Config error with a
// friendly message naming charly.yml. A remote (`@github.com/...`) ref is NOT exercised here — the
// build:ensure plugin (candy/plugin-build) routes those through the separate
// "remote-image-resolve" seam BEFORE ever calling this function, so resolveImageRefForEnsure no
// longer has (or needs) a remote-ref branch.
//
// No buildableShortNameForEnsure test lives here: that host function does not exist, because the
// build:ensure word resolves the build-fallback short name plugin-side —
// buildableShortNamePlugin in candy/plugin-build/ensure.go.
func TestResolveImageRefForEnsure_ShortNameRequiresCfg(t *testing.T) {
	_, err := resolveImageRefForEnsure("check-target", nil, "")
	if err == nil {
		t.Fatal("expected error for short name with nil cfg")
	}
	if !strings.Contains(err.Error(), "charly.yml") {
		t.Errorf("error should mention charly.yml, got: %v", err)
	}
}

// TestResolveBoxImageRegistryName_TheDocumentNamesTheRegistry pins D-CANDY-10 at the box-ref
// resolve: a box publishes under its document's effective default.image_registry, and its leaf name
// is the repository.
func TestResolveBoxImageRegistryName_TheDocumentNamesTheRegistry(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `default:
  image_registry: ghcr.io/example
fedora-src:
  source:
    oci: quay.io/fedora/fedora:43
    description: Fedora 43 image.
    os: fedora-os
fedora-os:
  os:
    description: Fedora 43.
    family: fedora
    package_manager: dnf
    init: {container: supervisord, system: systemd}
mybox:
  description: A box fixture.
  from: fedora-src
`)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	registry, name, err := resolveBoxImageRegistryName("mybox", cfg)
	if err != nil {
		t.Fatalf("resolveBoxImageRegistryName: %v", err)
	}
	if registry != "ghcr.io/example" || name != "mybox" {
		t.Fatalf("resolveBoxImageRegistryName = (%q, %q), want (%q, %q)", registry, name, "ghcr.io/example", "mybox")
	}
}

// TestLoad_ABoxAuthoringRegistryIsRejected pins that a box names no registry of its own
// (D-CANDY-10): the document's default.image_registry is the only place a publish registry is
// written, so a box `registry:` fails the load.
func TestLoad_ABoxAuthoringRegistryIsRejected(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "charly.yml", `default:
  image_registry: ghcr.io/example
fedora-src:
  source:
    oci: quay.io/fedora/fedora:43
    description: Fedora 43 image.
    os: fedora-os
fedora-os:
  os:
    description: Fedora 43.
    family: fedora
    package_manager: dnf
    init: {container: supervisord, system: systemd}
mybox:
  description: A box fixture.
  from: fedora-src
  registry: ghcr.io/other
`)
	_, err := LoadConfig(root)
	if err == nil {
		t.Fatal("LoadConfig accepted a box that authors registry:, want a load error")
	}
	if !strings.Contains(err.Error(), "registry") {
		t.Fatalf("LoadConfig error = %v, want it to name the registry field", err)
	}
}
