package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// nvidiaReport builds a synthetic VFIOReport with one NVIDIA GPU (vendor
// 0x10de) whose IOMMU group has two functions (the canonical RTX 4080 shape:
// VGA + audio), plus an AMD display GPU that must NOT be selected.
func nvidiaReport() spec.VFIOReport {
	// VFIOGpu is flattened (SDD conversion): spread via the shared
	// spec.NewVFIOGpu constructor.
	nvidia := spec.NewVFIOGpu(spec.VFIOPCIDevice{Addr: "0000:01:00.0", VendorID: "0x10de", DeviceID: "0x2702", IOMMUGroup: 13, Driver: "vfio-pci"})
	nvidia.GroupMembers = []spec.VFIOPCIDevice{
		{Addr: "0000:01:00.0", VendorID: "0x10de", IOMMUGroup: 13},
		{Addr: "0000:01:00.1", VendorID: "0x10de", IOMMUGroup: 13},
	}
	amd := spec.NewVFIOGpu(spec.VFIOPCIDevice{Addr: "0000:19:00.0", VendorID: "0x1002", DeviceID: "0x13c0", IOMMUGroup: 25, Driver: "amdgpu"})
	amd.GroupMembers = []spec.VFIOPCIDevice{{Addr: "0000:19:00.0", VendorID: "0x1002", IOMMUGroup: 25}}
	return spec.VFIOReport{
		IOMMUEnabled: true,
		IOMMUKind:    "amd",
		GPUs:         []spec.VFIOGpu{nvidia, amd},
	}
}

func TestNormalizePCIVendor(t *testing.T) {
	cases := map[string]string{
		"0x10de": "0x10de", "10de": "0x10de", "0X10DE": "0x10de", "10DE": "0x10de", "": "",
	}
	for in, want := range cases {
		if got := spec.NormalizePCIVendor(in); got != want {
			t.Errorf("normalizePCIVendor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSelectGPUByVendor(t *testing.T) {
	rep := nvidiaReport()
	g, ok := spec.SelectGPUByVendor(rep, "10DE") // case/prefix-insensitive
	if !ok {
		t.Fatal("expected to select the NVIDIA GPU")
	}
	if g.Addr != "0000:01:00.0" {
		t.Errorf("selected %s, want 0000:01:00.0 (NVIDIA, not the AMD card)", g.Addr)
	}
	if _, ok := spec.SelectGPUByVendor(rep, "0x8086"); ok {
		t.Error("expected no match for absent Intel vendor 0x8086")
	}
	if _, ok := spec.SelectGPUByVendor(spec.VFIOReport{}, "0x10de"); ok {
		t.Error("expected no match on an empty report")
	}
}

// The requiredGPUResource selection logic, and its coverage, live in
// candy/plugin-vm/gpu_allocate.go.

// TestResourceKind_Loads verifies a node-form resource: kind loads through the plugin
// path (runPluginKind → uf.PluginKinds["resource"], validated against the served
// #ResourceInput) and is read back into the typed map[string]*ResolvedResource by the
// Resources() accessor — resource is a plugin kind (candy/plugin-resource), not a typed
// core map.
func TestResourceKind_Loads(t *testing.T) {
	dir := t.TempDir()
	doc := `
nvidia-gpu:
  resource:
    gpu:
      vendor: "0x10de"
some-lock:
  resource: {}
`
	if err := os.WriteFile(filepath.Join(dir, spec.UnifiedFileName), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	uf, _, err := LoadUnified(dir)
	if err != nil {
		t.Fatalf("LoadUnified resource plugin kind: %v", err)
	}
	resources := resolveResources(uf)
	if resources["nvidia-gpu"] == nil || resources["nvidia-gpu"].Gpu == nil ||
		resources["nvidia-gpu"].Gpu.Vendor != "0x10de" {
		t.Fatalf("resource nvidia-gpu did not parse: %#v", resources["nvidia-gpu"])
	}
	if resources["nvidia-gpu"].Gpu == nil {
		t.Error("nvidia-gpu should carry a gpu selector")
	}
	if resources["some-lock"] == nil || resources["some-lock"].Gpu != nil {
		t.Error("selector-less some-lock should carry no gpu selector")
	}
}

// The root-wins name-keyed merge is mergePluginKindsMap — covered by
// TestMergePluginKindsMap_NameKeyedOverride + the resource arm of
// TestEmbeddedDefaults_AllVocabKindsOverridable.

// The GPU auto-allocation coverage (TestVfioGpuToHostdevs / TestAutoAllocate_* /
// TestWriteInstanceOverride_PreservesClassification) lives in candy/plugin-vm
// with the `charly vm create` create pipeline (autoAllocateExclusiveGPUs +
// vfioGpuToHostdevs + the instance-override persistence). Core keeps only the
// resource-vocabulary predicates tested above.
