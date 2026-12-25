package main

import (
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// TestDnfConfigInherit verifies a child distro inherits the parent's Dnf when
// it declares none, and its own Dnf wins when set — same per-field merge as
// the other DistroDef sub-blocks (BaseUser, Pacstrap, …).
func TestDnfConfigInherit(t *testing.T) {
	dc := &spec.DistroConfig{Distro: map[string]*spec.ResolvedDistro{
		"fedora": {
			Bootstrap: spec.Bootstrap{InstallCmd: "dnf install -y"},
			Dnf:       &spec.Dnf{MaxParallelDownloads: 10, Fastestmirror: true},
		},
		"fedora-child":  {Inherits: "fedora"},                                          // no own Dnf → inherits
		"fedora-child2": {Inherits: "fedora", Dnf: &spec.Dnf{MaxParallelDownloads: 3}}, // own Dnf wins
	}}

	got := dc.ResolveDistro([]string{"fedora-child"})
	if got == nil || got.Dnf == nil {
		t.Fatal("expected inherited Dnf on child")
	}
	if got.Dnf.MaxParallelDownloads != 10 || !got.Dnf.Fastestmirror {
		t.Errorf("inherited Dnf = %+v, want {10 true}", *got.Dnf)
	}

	got2 := dc.ResolveDistro([]string{"fedora-child2"})
	if got2 == nil || got2.Dnf == nil || got2.Dnf.MaxParallelDownloads != 3 {
		t.Errorf("child's own Dnf should win, got %+v", got2)
	}
}

// TestFormatForDistroID: hostenv.FormatForDistroID maps the ids of os-release to package formats, and FormatHint
// goes by it.
func TestFormatForDistroID(t *testing.T) {
	cases := map[string]string{
		"fedora": "rpm", "rhel": "rpm", "ubuntu": "deb", "debian": "deb",
		"arch": "pac", "cachyos": "pac", "endeavouros": "pac", "unknown-distro": "",
	}
	for id, want := range cases {
		if got := hostenv.FormatForDistroID(id); got != want {
			t.Errorf("FormatForDistroID(%q) = %q, want %q", id, got, want)
		}
	}
	// FormatHint walks ID then ID_LIKE through the same table.
	hd := &hostenv.HostDistro{ID: "weird", IDLike: []string{"arch"}}
	if got := hd.FormatHint(); got != "pac" {
		t.Errorf("FormatHint via ID_LIKE = %q, want pac", got)
	}
}

func TestDnfConfigParse(t *testing.T) {
	var d spec.ResolvedDistro
	if err := yaml.Unmarshal([]byte("dnf:\n  max_parallel_downloads: 10\n  fastestmirror: true\n"), &d); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if d.Dnf == nil {
		t.Fatal("expected Dnf parsed")
	}
	if d.Dnf.MaxParallelDownloads != 10 || !d.Dnf.Fastestmirror {
		t.Errorf("Dnf = %+v, want {10 true}", *d.Dnf)
	}
}
