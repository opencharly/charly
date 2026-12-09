package main

// deploynode_need_loader_test.go — the loader control for D-CAP-6/D-HW-1: an authored
// deployment's `need:` must survive LoadUnified into the Deploy entry the deploy plugin
// receives (spec.Deploy.Need, spec v0.2026342.2205+). The fixture is a literal, hand-authored
// YAML string — the on-disk node-form shape charly's loader must parse regardless of who
// produced the bytes.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

func TestDeployNode_NeedRoundTrip_Loader(t *testing.T) {
	dir := t.TempDir()
	src := `gpu-pod:
    pod:
        image: foo
        need:
            gpu:
                amd:
                    memory: 8G
            device:
                kvm: {}
`
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(src), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	uf, ok, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	if !ok || uf == nil {
		t.Fatal("LoadUnified returned no project")
	}
	dc := testProjectDeployConfig(uf)
	if dc == nil {
		t.Fatal("testProjectDeployConfig returned nil")
	}

	pod := dc.Deploy["gpu-pod"]
	if got := pod.Need.Gpu["amd"].Memory; got != "8G" {
		t.Fatalf("gpu-pod need gpu amd memory = %q, want 8G (need: did not survive the load)", got)
	}
	if _, ok := pod.Need.Device["kvm"]; !ok {
		t.Fatalf("gpu-pod need device kvm missing: %+v", pod.Need.Device)
	}
}
